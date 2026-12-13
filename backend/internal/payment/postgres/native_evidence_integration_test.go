//go:build integration

package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_evidence_integration_test.go exercises native financial custody against
// the complete migrated PostgreSQL schema. Hand-authored synthetic evidence isolates
// native policy boundaries; the installed TS/Go service suite separately qualifies
// actual SDK serialization. Each case retains distinct payer, plan and transaction
// identities without deleting another case's financial effects or test data.

// nativeFinancialFixture retains one synthetic payer and its original immutable order.
type nativeFinancialFixture struct {
	db       *sql.DB                    // Owned disposable database handle.
	store    *NativeStore               // Production native custody implementation.
	purchase *payment.NativePurchase    // Original retained native order.
	scope    payment.NativePaymentScope // Fixed synthetic financial namespace.
	producer string                     // Distinct synthetic evidence publisher.
	ctx      context.Context            // Bounded integration operation context.
}

// nativeManualPaymentHostFixture returns stable synthetic transfer instructions for one-time dispatch tests.
type nativeManualPaymentHostFixture struct {
	calls      int      // Number of idempotent host dispatch attempts.
	requestKey string   // First native request identity observed by the fixture.
	refreshed  []string // SDK intents read back by the lost-notification recovery.
}

// newNativeFinancialFixture seeds a distinct payer in the fully migrated test database.
// Public purchase preparation retains the quote before any evidence is submitted.
// Cleanup closes only this fixture's pool and leaves assertions' durable rows intact.
func newNativeFinancialFixture(t *testing.T) *nativeFinancialFixture {
	t.Helper()
	return newNativeFinancialProfileFixture(t, "monthly")
}

// newNativeFinancialProfileFixture retains a distinct payer and one selected sandbox catalog profile.
func newNativeFinancialProfileFixture(t *testing.T, profile string) *nativeFinancialFixture {
	t.Helper()
	return newNativeFinancialScopeFixture(t, profile, "sandbox")
}

// newNativeFinancialScopeFixture retains a distinct payer and one catalog profile in the selected
// environment. A production one-time fixture builds its store with the production transfer policy,
// the only policy NewNativeStore admits for the production NOWPayments scope.
func newNativeFinancialScopeFixture(t *testing.T, profile, environment string) *nativeFinancialFixture {
	t.Helper()
	db := openNativeTestDatabase(t)
	db.SetMaxOpenConns(6)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	identity := uuid.NewString()
	var userID, planID, groupID int64
	if err := db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,username) VALUES($1,'synthetic-unused-password','Native financial fixture') RETURNING id`, identity+"@native.invalid").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES($1) RETURNING id`, "native-financial-"+identity).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `INSERT INTO subscription_plans(name,price,monthly_limit_usd) VALUES('Native fixture',10,10) RETURNING id`).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	scope := payment.NativePaymentScope{ApplicationID: "native-test", Provider: "paddle", PaymentAccountID: "merchant-fixture", Environment: environment}
	var options []NativeStoreOption
	if profile == "one_time" {
		scope.Provider = "nowpayments"
		if environment == "production" {
			options = append(options, WithTransferPolicy(payment.NativeTransferProductionTron))
		}
	}
	producer := "native-fixture-" + identity
	store, err := NewNativeStore(db, scope, producer, options...)
	if err != nil {
		t.Fatal(err)
	}
	catalog := payment.NativeCatalogOffer{
		PlanID: planID, ExpectedMinorUnits: "1000", AllowanceUSD: 10,
		Offer: payment.NativeOffer{ApplicationID: scope.ApplicationID, OfferID: "monthly-v1", Version: "1", PolicyVersion: "q4a-1", Profile: "monthly", Currency: "USD", Lines: []payment.NativeOfferLine{{ProviderPriceRef: "pri_01j00000000000000000000001", BenefitSlotID: "native_allowance", Quantity: 1}}},
		Terms: billing.NativePaidTerms{PlanName: "Native fixture", OfferID: "monthly-v1", OfferVersion: "1", PolicyVersion: "q4a-1", GroupIDs: []int64{groupID}, GroupRates: map[int64]float64{groupID: 1}, Models: []string{"gpt-5.1"}, MaxInputBytes: 65536, MaxOutputTokens: 128, MaxAccepted: 1, MaxRequestCostUSD: 1},
	}
	if profile == "one_time" {
		catalog.Offer.Profile = "one_time"
		catalog.Offer.Lines = []payment.NativeOfferLine{}
		catalog.Offer.FixedQuote = &payment.NativeFixedQuote{QuoteID: "quote-fixture", BenefitSlotID: "native_allowance", Amount: payment.NativeMoney{Currency: "USD", MinorUnits: "1000"}}
	}
	if _, err := payment.NewNativeRecurring(payment.NativePaymentConnection{Store: store, Scope: scope, Offers: []payment.NativeCatalogOffer{catalog}}); err != nil {
		t.Fatal(err)
	}
	purchase, err := store.Prepare(ctx, userID, "native:"+strconv.FormatInt(userID, 10)+":financial-test-order", scope, catalog)
	if err != nil {
		t.Fatal(err)
	}
	return &nativeFinancialFixture{db: db, store: store, purchase: purchase, scope: scope, producer: producer, ctx: ctx}
}

// openNativeTestDatabase opens a pool on the migrated qualification database, closed when the test ends.
// It skips outside the native PostgreSQL launcher.
func openNativeTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("GETTOK_NATIVE_DATABASE_URL")
	if dsn == "" {
		t.Skip("run the native PostgreSQL qualification launcher")
	}
	db, err := postgresinfra.Open(dsn, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close native test database: %v", err)
		}
	})
	return db
}

// complete builds an independent synthetic paid fact with exact calendar-month boundaries.
func (f *nativeFinancialFixture) complete(t *testing.T, index int, revision int64) *payment.NativeEvidenceEnvelope {
	t.Helper()
	starts := time.Date(2026, time.Month(10+index), 1, 0, 0, 0, 123456000, time.UTC)
	ends := starts.AddDate(0, 1, 0)
	transaction := fmt.Sprintf("txn_%026d", f.purchase.UserID*100+int64(index)+1)
	message := &payment.NativeEvidenceEnvelope{EnvelopeVersion: 1, SchemaVersion: 1, ProducerNamespace: f.producer, Scope: f.scope, Revision: revision, Kind: "complete", Adjustments: []json.RawMessage{}, Flags: []string{}}
	message.Aggregate.Type = "transaction"
	message.Aggregate.ID = transaction
	identity, _ := json.Marshal([]any{f.producer, f.scope, message.Aggregate, revision})
	sum := sha256.Sum256(identity)
	message.MessageID = hex.EncodeToString(sum[:])
	classification := "initial"
	if index != 0 {
		classification = "renewal"
	}
	money := payment.NativeMoney{Currency: "USD", MinorUnits: "1000"}
	// The current SDK decoder reports each line's tax split; this synthetic line has no tax.
	zero := payment.NativeMoney{Currency: "USD", MinorUnits: "0"}
	split := &payment.NativeLineBreakdown{Subtotal: money, Discount: zero, Tax: zero}
	message.Completion = &payment.NativeCompletion{
		FactID: "synthetic-fact-" + transaction, Scope: f.scope, TransactionRef: transaction,
		IntentID: "intent-" + strconv.FormatInt(f.purchase.UserID, 10), BuyerID: strconv.FormatInt(f.purchase.UserID, 10), SubscriptionBasisID: "binding-" + strconv.FormatInt(f.purchase.UserID, 10),
		ProviderSubscriptionRef: fmt.Sprintf("sub_%026d", f.purchase.UserID), Classification: classification, Offer: f.purchase.Catalog.Offer, Total: money,
		Lines:  []payment.NativeCompletionLine{{ProviderLineRef: "line-initial", BenefitSlotID: "native_allowance", Amount: money, Breakdown: split, Quantity: 1, Period: &payment.NativePaidInterval{StartsAt: starts.Format(time.RFC3339Nano), EndsAt: ends.Format(time.RFC3339Nano)}}},
		Source: payment.NativeEvidenceSource{Kind: "verified_webhook", ReceiptID: "receipt-" + transaction, RepresentationDigest: message.MessageID, DecoderVersion: "synthetic-1", APIProfile: "paddle-api1"},
	}
	return message
}

// evidenceBytes serializes a native policy vector and calculates its detached raw-body digest.
func evidenceBytes(t *testing.T, message *payment.NativeEvidenceEnvelope) ([]byte, string) {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

// receive submits a policy vector through the public production custody capability.
func (f *nativeFinancialFixture) receive(t *testing.T, message *payment.NativeEvidenceEnvelope) payment.NativeEvidenceReceipt {
	t.Helper()
	raw, digest := evidenceBytes(t, message)
	receipt, err := f.store.Receive(f.ctx, raw, digest, f.purchase.RequestKey)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

// count reads a payer-owned financial quantity for independent persisted assertions.
func (f *nativeFinancialFixture) count(t *testing.T, query string) int {
	t.Helper()
	var count int
	if err := f.db.QueryRowContext(f.ctx, query, f.purchase.UserID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// TestNativePaymentsCommitAndDuplicate delivers one paid fact concurrently after
// a lost acknowledgment. Every receipt retains one committed grant and original
// order, with exact old paid dates and no allowance replenishment.
func TestNativePaymentsCommitAndDuplicate(t *testing.T) {
	f := newNativeFinancialFixture(t)
	message := f.complete(t, 0, 1)
	first := f.receive(t, message)
	if first.Disposition != "applied" {
		t.Fatalf("not applied: %#v", first)
	}
	raw, digest := evidenceBytes(t, message)
	secondWorker, err := NewNativeStore(f.db, f.scope, f.producer)
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	errorsSeen := make(chan error, 8)
	for worker := range 8 {
		wait.Go(func() {
			store := f.store
			if worker%2 == 1 {
				store = secondWorker
			}
			receipt, err := store.Receive(f.ctx, raw, digest, f.purchase.RequestKey)
			if err == nil && (receipt.MessageID != first.MessageID || receipt.BodyDigest != first.BodyDigest) {
				err = fmt.Errorf("changed repeated receipt")
			}
			errorsSeen <- err
		})
	}
	wait.Wait()
	close(errorsSeen)
	for err := range errorsSeen {
		if err != nil {
			t.Fatal(err)
		}
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 1 || f.count(t, `SELECT COUNT(*) FROM payment_orders WHERE user_id=$1`) != 1 {
		t.Fatal("duplicate financial effect")
	}
	var start, end, anchor time.Time
	var allowance, usage float64
	var orderID int64
	if err := f.db.QueryRowContext(f.ctx, `SELECT starts_at,expires_at,monthly_window_start,monthly_limit_usd,monthly_usage_usd,source_order_id FROM user_subscriptions WHERE user_id=$1`, f.purchase.UserID).Scan(&start, &end, &anchor, &allowance, &usage, &orderID); err != nil {
		t.Fatal(err)
	}
	expectedStart, _ := time.Parse(time.RFC3339Nano, message.Completion.Lines[0].Period.StartsAt)
	expectedEnd, _ := time.Parse(time.RFC3339Nano, message.Completion.Lines[0].Period.EndsAt)
	if !start.Equal(expectedStart) || !end.Equal(expectedEnd) || !anchor.Equal(start) || allowance != 10 || usage != 0 || orderID != f.purchase.OrderID {
		t.Fatal("paid interval or immutable allowance drifted")
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-another", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("parallel recurring purchase admitted: %v", err)
	}
}

// TestNativePaymentsRenewalReorderAndAdverse receives renewal before the original
// paid binding, then replays it when initial evidence commits. A later refund
// holds only the original cycle and preserves the unrelated renewed allowance.
func TestNativePaymentsRenewalReorderAndAdverse(t *testing.T) {
	f := newNativeFinancialFixture(t)
	renewal := f.complete(t, 1, 1)
	if receipt := f.receive(t, renewal); receipt.Disposition != "held" {
		t.Fatal("unbound renewal granted")
	}
	initial := f.complete(t, 0, 1)
	f.receive(t, initial)
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 2 || f.count(t, `SELECT COUNT(*) FROM payment_orders WHERE user_id=$1`) != 2 {
		t.Fatal("renewal did not retain its own order and grant")
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=7 WHERE user_id=$1 AND source_order_id=$2`, f.purchase.UserID, f.purchase.OrderID); err != nil {
		t.Fatal(err)
	}
	adverse := f.complete(t, 0, 2)
	adverse.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
	if receipt := f.receive(t, adverse); receipt.Disposition != "held" {
		t.Fatal("adverse completion accepted as fresh payment")
	}
	var held bool
	var used float64
	if err := f.db.QueryRowContext(f.ctx, `SELECT refund_hold_operation_id IS NOT NULL,monthly_usage_usd FROM user_subscriptions WHERE user_id=$1 AND source_order_id=$2`, f.purchase.UserID, f.purchase.OrderID).Scan(&held, &used); err != nil {
		t.Fatal(err)
	}
	if !held || used != 7 {
		t.Fatal("original adverse hold erased usage or failed to hold")
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND refund_hold_operation_id IS NULL`) != 1 {
		t.Fatal("old-cycle refund held an unrelated renewal")
	}
	f.receive(t, initial)
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 2 {
		t.Fatal("positive replay duplicated allowance")
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=5 WHERE user_id=$1 AND source_order_id<>$2`, f.purchase.UserID, f.purchase.OrderID); err != nil {
		t.Fatal(err)
	}
	f.receive(t, renewal)
	f.receive(t, f.complete(t, 1, 2))
	if err := f.db.QueryRowContext(f.ctx, `SELECT SUM(monthly_usage_usd) FROM user_subscriptions WHERE user_id=$1`, f.purchase.UserID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if used != 12 {
		t.Fatal("renewal receipt or new positive revision replenished consumed allowance")
	}
}

// TestNativePaymentsConflictingDelivery retains the original receipt and every
// conflicting body or detached key. Conflicts never ACK or create another grant,
// and the original paid grant receives a reconciliation hold.
func TestNativePaymentsConflictingDelivery(t *testing.T) {
	f := newNativeFinancialFixture(t)
	message := f.complete(t, 0, 1)
	f.receive(t, message)
	original, digest := evidenceBytes(t, message)
	if _, err := f.store.Receive(f.ctx, original, digest, f.purchase.RequestKey+"-conflict"); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
		t.Fatalf("key conflict acknowledged: %v", err)
	}
	message.Completion.Total.MinorUnits = "999"
	conflicting, newDigest := evidenceBytes(t, message)
	if _, err := f.store.Receive(f.ctx, conflicting, newDigest, f.purchase.RequestKey); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
		t.Fatalf("body conflict acknowledged: %v", err)
	}
	var stored []byte
	var storedDigest string
	var conflicts int
	if err := f.db.QueryRowContext(f.ctx, `SELECT body,body_digest FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id=$2`, f.producer, message.MessageID).Scan(&stored, &storedDigest); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(original) || storedDigest != digest {
		t.Fatal("conflict overwrote original custody")
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM gettok_native_payment_conflicts WHERE producer_namespace=$1`, f.producer).Scan(&conflicts); err != nil {
		t.Fatal(err)
	}
	if conflicts != 2 || f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND refund_hold_operation_id IS NOT NULL`) != 1 {
		t.Fatal("conflict bytes or original hold were lost")
	}
	if _, err := f.store.Receive(f.ctx, original, digest, f.purchase.RequestKey); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
		t.Fatalf("known conflicted receipt became ordinary ACK: %v", err)
	}
}

// TestNativePaymentsNewRevisionDetachedKeyConflict holds a funded transaction when a later revision names another purchase.
// The original receipt stays intact, the grant keeps its usage, and the conflicting delivery receives no ACK.
func TestNativePaymentsNewRevisionDetachedKeyConflict(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	original := f.manualCompletion(t, 0, 1)
	originalRaw, originalDigest := evidenceBytes(t, original)
	if _, err := f.store.Receive(f.ctx, originalRaw, originalDigest, f.purchase.RequestKey); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=4 WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`, f.purchase.UserID); err != nil {
		t.Fatal(err)
	}
	conflict := f.manualCompletion(t, 0, 2)
	conflictRaw, conflictDigest := evidenceBytes(t, conflict)
	wrongKey := f.purchase.RequestKey + "-wrong"
	if _, err := f.store.Receive(f.ctx, conflictRaw, conflictDigest, wrongKey); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
		t.Fatalf("new revision with a detached-key conflict was acknowledged: %v", err)
	}
	var conflicts, conflictingReceipts int
	if err := f.db.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM gettok_native_payment_conflicts
WHERE producer_namespace=$1 AND message_id=$2 AND body_digest=$3 AND purchase_key=$4`, f.producer, conflict.MessageID, conflictDigest, wrongKey).Scan(&conflicts); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM gettok_native_payment_receipts
WHERE producer_namespace=$1 AND message_id=$2`, f.producer, conflict.MessageID).Scan(&conflictingReceipts); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	var storedDigest, disposition string
	if err := f.db.QueryRowContext(f.ctx, `SELECT body,body_digest,disposition FROM gettok_native_payment_receipts
WHERE producer_namespace=$1 AND message_id=$2`, f.producer, original.MessageID).Scan(&stored, &storedDigest, &disposition); err != nil {
		t.Fatal(err)
	}
	var held bool
	var used float64
	if err := f.db.QueryRowContext(f.ctx, `SELECT refund_hold_operation_id IS NOT NULL,monthly_usage_usd
FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`, f.purchase.UserID).Scan(&held, &used); err != nil {
		t.Fatal(err)
	}
	if conflicts != 1 || conflictingReceipts != 0 || string(stored) != string(originalRaw) ||
		storedDigest != originalDigest || disposition != "held" || !held || used != 4 ||
		f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`) != 1 {
		t.Fatal("detached-key conflict lost original custody, grant hold, or usage")
	}
	purchase, err := f.store.FindRequest(f.ctx, f.purchase.UserID, f.purchase.RequestKey)
	if err != nil || purchase.State != "held" {
		t.Fatalf("original purchase was not held: %+v %v", purchase, err)
	}
	if _, err := f.store.Receive(f.ctx, originalRaw, originalDigest, f.purchase.RequestKey); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
		t.Fatalf("conflicted original receipt became an ACK: %v", err)
	}
}

// TestNativePaymentsRejectUnqualifiedFacts supplies wrong money, payer, revision
// and precision without any native allowance. Adverse evidence before completion
// remains effective when a later apparently positive fact arrives for that transaction.
func TestNativePaymentsRejectUnqualifiedFacts(t *testing.T) {
	f := newNativeFinancialFixture(t)
	for index, change := range []func(*payment.NativeEvidenceEnvelope){
		func(m *payment.NativeEvidenceEnvelope) {
			m.Completion.Total.MinorUnits = "1001"
			m.Completion.Lines[0].Amount.MinorUnits = "1001"
		},
		func(m *payment.NativeEvidenceEnvelope) { m.Completion.BuyerID = "another-payer" },
		func(m *payment.NativeEvidenceEnvelope) { m.SchemaVersion = 2 },
		func(m *payment.NativeEvidenceEnvelope) {
			m.Completion.Lines[0].Period.StartsAt = "2026-10-01T00:00:00.123456789Z"
		},
	} {
		message := f.complete(t, 0, int64(index+1))
		change(message)
		if receipt := f.receive(t, message); receipt.Disposition != "held" {
			t.Fatal("unqualified fact granted")
		}
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 0 {
		t.Fatal("unqualified evidence issued allowance")
	}
	adverse := f.complete(t, 0, 5)
	adverse.Completion = nil
	adverse.Flags = []string{"pending_adverse"}
	raw, digest := evidenceBytes(t, adverse)
	if _, err := f.store.Receive(f.ctx, raw, digest, ""); err != nil {
		t.Fatal(err)
	}
	if receipt := f.receive(t, f.complete(t, 0, 6)); receipt.Disposition != "held" {
		t.Fatal("completion bypassed earlier adverse custody")
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 0 {
		t.Fatal("adverse transaction issued allowance")
	}
}

// TestNativePaymentsTaxOnTopGrantsOnce pays the 10.00 plan with 2.00 tax added on top.
// The store holds a revision whose line has no tax split as paid_split_missing without
// blocking a later revision of the same transaction (the real SDK never adds a split to a
// retained completion; this pins the store's behavior). The webhook with the split then
// grants one cycle with the plan's fixed allowance and records the 12.00 collected; the
// same transaction recovered through the API later changes nothing.
func TestNativePaymentsTaxOnTopGrantsOnce(t *testing.T) {
	f := newNativeFinancialFixture(t)
	splitless := f.complete(t, 0, 1)
	splitless.Completion.Lines[0].Breakdown = nil
	f.receiveHeld(t, splitless, "paid_split_missing")
	taxOnTop := func(revision int64) *payment.NativeEvidenceEnvelope {
		message := f.complete(t, 0, revision)
		paid := payment.NativeMoney{Currency: "USD", MinorUnits: "1200"}
		message.Completion.Total, message.Completion.Lines[0].Amount = paid, paid
		message.Completion.Lines[0].Breakdown = &payment.NativeLineBreakdown{
			Subtotal: payment.NativeMoney{Currency: "USD", MinorUnits: "1000"},
			Discount: payment.NativeMoney{Currency: "USD", MinorUnits: "0"},
			Tax:      payment.NativeMoney{Currency: "USD", MinorUnits: "200"},
		}
		return message
	}
	if receipt := f.receive(t, taxOnTop(2)); receipt.Disposition != "applied" {
		t.Fatalf("tax on top was not granted: %#v", receipt)
	}
	recovered := taxOnTop(3)
	recovered.Completion.Source.Kind = "authenticated_api"
	if receipt := f.receive(t, recovered); receipt.Disposition != "applied" {
		t.Fatalf("recovered receipt changed the outcome: %#v", receipt)
	}
	var allowance float64
	var collected string
	if err := f.db.QueryRowContext(f.ctx, `SELECT s.monthly_limit_usd,c.minor_units FROM user_subscriptions s
JOIN gettok_native_paid_cycles c ON c.id=s.native_paid_cycle_id WHERE s.user_id=$1`, f.purchase.UserID).Scan(&allowance, &collected); err != nil {
		t.Fatal(err)
	}
	if allowance != 10 || collected != "1200" || f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 1 ||
		f.count(t, `SELECT COUNT(*) FROM payment_orders WHERE user_id=$1`) != 1 {
		t.Fatal("tax changed the allowance or issued a second grant")
	}
}

// TestNativePaymentsImmutableGrantAndOverlap attempts to rewrite purchased terms
// and deliver overlapping paid periods. Database protection keeps the original
// quota and dates, while ambiguous overlapping payment remains durable held work.
func TestNativePaymentsImmutableGrantAndOverlap(t *testing.T) {
	f := newNativeFinancialFixture(t)
	f.receive(t, f.complete(t, 0, 1))
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_limit_usd=1000 WHERE user_id=$1`, f.purchase.UserID); err == nil {
		t.Fatal("paid grant terms became mutable")
	}
	// Without the evidence transaction's marker, even an earlier end is refused.
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET expires_at=expires_at-interval '1 day' WHERE user_id=$1`, f.purchase.UserID); err == nil {
		t.Fatal("paid grant end became mutable without an early renewal")
	}
	// The marker alone is not enough: an earlier end needs a successor paid
	// cycle starting there, and no end may leave the grant's own paid cycle.
	for _, change := range []string{`expires_at-interval '1 day'`, `expires_at+interval '1 day'`, `starts_at`} {
		if err := f.markedEnd(t, "2026-10-01T00:00:00.123456Z", change); err == nil {
			t.Fatalf("grant end marker allowed expires_at=%s", change)
		}
	}
	// An early renewal of the same subscription ends the current grant at the
	// renewal start, so the two paid allowances never overlap.
	renewal := f.complete(t, 1, 1)
	renewal.Completion.Lines[0].Period = &payment.NativePaidInterval{StartsAt: "2026-10-15T00:00:00Z", EndsAt: "2026-11-15T00:00:00Z"}
	if receipt := f.receive(t, renewal); receipt.Disposition != "applied" {
		t.Fatalf("early renewal disposition %q", receipt.Disposition)
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions a JOIN user_subscriptions b ON a.user_id=b.user_id AND a.id<b.id
WHERE a.user_id=$1 AND a.starts_at<b.expires_at AND b.starts_at<a.expires_at`) != 0 {
		t.Fatal("early renewal overlapped paid allowances")
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND starts_at='2026-10-01T00:00:00.123456Z' AND expires_at='2026-10-15T00:00:00Z'`) != 1 {
		t.Fatal("early renewal did not end the current grant at the renewal start")
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions g JOIN gettok_native_paid_cycles c ON c.id=g.native_paid_cycle_id
WHERE g.user_id=$1 AND c.starts_at='2026-10-15T00:00:00Z' AND g.starts_at=c.starts_at AND g.expires_at=c.ends_at`) != 1 {
		t.Fatal("early renewal grant lost its exact provider period")
	}
	if f.count(t, `SELECT COUNT(*) FROM gettok_native_paid_cycles c JOIN gettok_native_purchases p ON p.id=c.purchase_id WHERE p.user_id=$1 AND c.ends_at='2026-11-01T00:00:00.123456Z'`) != 1 {
		t.Fatal("original paid cycle lost its provider period")
	}
	// While the successor is in good standing, the predecessor can neither get
	// its old end back nor end anywhere but at the successor start.
	for _, change := range []string{`'2026-11-01T00:00:00.123456Z'`, `'2026-10-10T00:00:00Z'`} {
		if err := f.markedEnd(t, "2026-10-01T00:00:00.123456Z", change); err == nil {
			t.Fatalf("grant end marker allowed expires_at=%s beside a usable successor", change)
		}
	}
	copy := f.complete(t, 0, 1)
	expectation := payment.NativePaymentExpectation{UserID: f.purchase.UserID, Offer: f.purchase.Catalog.Offer, ExpectedMinorUnits: "1000"}
	one, err := payment.ValidateNativeCycle(copy, expectation)
	if err != nil {
		t.Fatal(err)
	}
	copy.Scope.ApplicationID = "changed-alias"
	copy.Completion.Scope = copy.Scope
	copy.Completion.Offer.ApplicationID = "changed-alias"
	expectation.Offer.ApplicationID = "changed-alias"
	two, err := payment.ValidateNativeCycle(copy, expectation)
	if err != nil {
		t.Fatal(err)
	}
	if one.CycleID != two.CycleID {
		t.Fatal("application alias changed financial cycle identity")
	}
}

// TestNativePaymentsEarlyRenewalHoldsOtherOverlaps keeps every overlap that is not
// a plain early renewal of the payer's current unheld grant on hold, and leaves
// every existing grant end unchanged.
func TestNativePaymentsEarlyRenewalHoldsOtherOverlaps(t *testing.T) {
	cases := []struct {
		name    string
		period  payment.NativePaidInterval
		hold    bool // The current grant is refunded first.
		renewed bool // A regular renewal follows the current grant first.
	}{
		{name: "starts before the current grant", period: payment.NativePaidInterval{StartsAt: "2026-09-15T00:00:00Z", EndsAt: "2026-10-15T00:00:00Z"}},
		{name: "ends with the current grant", period: payment.NativePaidInterval{StartsAt: "2026-10-05T00:00:00.123456Z", EndsAt: "2026-11-01T00:00:00.123456Z"}},
		{name: "current grant is on refund hold", period: payment.NativePaidInterval{StartsAt: "2026-10-15T00:00:00Z", EndsAt: "2026-11-15T00:00:00Z"}, hold: true},
		{name: "overlaps two grants", period: payment.NativePaidInterval{StartsAt: "2026-10-15T00:00:00Z", EndsAt: "2026-11-15T00:00:00Z"}, renewed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newNativeFinancialFixture(t)
			f.receive(t, f.complete(t, 0, 1))
			grants := 1
			if tc.hold {
				adverse := f.complete(t, 0, 2)
				adverse.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
				if receipt := f.receive(t, adverse); receipt.Disposition != "held" {
					t.Fatal("refund did not hold the current grant")
				}
			}
			if tc.renewed {
				if receipt := f.receive(t, f.complete(t, 1, 1)); receipt.Disposition != "applied" {
					t.Fatalf("regular renewal disposition %q", receipt.Disposition)
				}
				grants = 2
			}
			ends := f.grantEnds(t)
			renewal := f.complete(t, 2, 1)
			period := tc.period
			renewal.Completion.Lines[0].Period = &period
			if receipt := f.receive(t, renewal); receipt.Disposition != "held" {
				t.Fatalf("overlapping renewal disposition %q", receipt.Disposition)
			}
			if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != grants {
				t.Fatal("held overlap issued another allowance")
			}
			if got := f.grantEnds(t); !slices.Equal(got, ends) {
				t.Fatalf("held overlap changed grant ends from %v to %v", ends, got)
			}
		})
	}
}

// TestNativePaymentsEarlyRenewalOtherPurchaseHeld keeps a renewal of the
// payer's later purchase on hold when its period overlaps the grant of an
// earlier purchase. Only a successor of the same purchase and provider
// subscription may end a grant early.
func TestNativePaymentsEarlyRenewalOtherPurchaseHeld(t *testing.T) {
	f := newNativeFinancialFixture(t)
	f.receive(t, f.complete(t, 0, 1))
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET state='canceled' WHERE id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	second, err := f.store.Prepare(f.ctx, f.purchase.UserID, "native:"+strconv.FormatInt(f.purchase.UserID, 10)+":second-order", f.scope, f.purchase.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	other := *f
	other.purchase = second
	// The second purchase has its own checkout intent, binding and provider subscription.
	// The reference must not collide with another fixture payer's subscription.
	reference := fmt.Sprintf("sub_%025dx", f.purchase.UserID)
	ownIdentity := func(message *payment.NativeEvidenceEnvelope) {
		message.Completion.ProviderSubscriptionRef = reference
		message.Completion.IntentID = "intent-second-" + strconv.FormatInt(f.purchase.UserID, 10)
		message.Completion.SubscriptionBasisID = "binding-second-" + strconv.FormatInt(f.purchase.UserID, 10)
	}
	initial := other.complete(t, 3, 1)
	initial.Completion.Classification = "initial"
	ownIdentity(initial)
	if receipt := other.receive(t, initial); receipt.Disposition != "applied" {
		t.Fatalf("second purchase initial disposition %q", receipt.Disposition)
	}
	ends := f.grantEnds(t)
	renewal := other.complete(t, 4, 1)
	ownIdentity(renewal)
	renewal.Completion.Lines[0].Period = &payment.NativePaidInterval{StartsAt: "2026-10-15T00:00:00Z", EndsAt: "2026-11-15T00:00:00Z"}
	if receipt := other.receive(t, renewal); receipt.Disposition != "held" {
		t.Fatalf("renewal over another purchase disposition %q", receipt.Disposition)
	}
	var reason string
	if err := f.db.QueryRowContext(f.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id=$2`, f.producer, renewal.MessageID).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason != "overlapping_paid_period" {
		t.Fatalf("renewal over another purchase was held as %q", reason)
	}
	if got := f.grantEnds(t); !slices.Equal(got, ends) {
		t.Fatalf("renewal of another purchase changed grant ends from %v to %v", ends, got)
	}
}

// TestNativePaymentsEarlyRenewalAdverseRestoresPredecessor refunds early
// renewals and checks that each predecessor gets back the paid time it lost,
// but never overlaps a later grant that is still usable.
func TestNativePaymentsEarlyRenewalAdverseRestoresPredecessor(t *testing.T) {
	refund := func(t *testing.T, f *nativeFinancialFixture, index int) {
		t.Helper()
		adverse := f.complete(t, index, 2)
		adverse.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
		if receipt := f.receive(t, adverse); receipt.Disposition != "held" {
			t.Fatalf("refund of renewal %d disposition %q", index, receipt.Disposition)
		}
	}
	renew := func(t *testing.T, f *nativeFinancialFixture, index int, starts, ends string) *payment.NativeEvidenceEnvelope {
		t.Helper()
		renewal := f.complete(t, index, 1)
		renewal.Completion.Lines[0].Period = &payment.NativePaidInterval{StartsAt: starts, EndsAt: ends}
		if receipt := f.receive(t, renewal); receipt.Disposition != "applied" {
			t.Fatalf("early renewal %d disposition %q", index, receipt.Disposition)
		}
		return renewal
	}
	usableOverlaps := `SELECT COUNT(*) FROM user_subscriptions a JOIN user_subscriptions b ON a.user_id=b.user_id AND a.id<b.id
WHERE a.user_id=$1 AND a.refund_hold_operation_id IS NULL AND b.refund_hold_operation_id IS NULL AND a.starts_at<b.expires_at AND b.starts_at<a.expires_at`
	t.Run("single", func(t *testing.T) {
		f := newNativeFinancialFixture(t)
		f.receive(t, f.complete(t, 0, 1))
		renew(t, f, 1, "2026-10-15T00:00:00Z", "2026-11-15T00:00:00Z")
		refund(t, f, 1)
		want := []string{"2026-11-01T00:00:00.123456Z", "2026-11-15T00:00:00Z"}
		if got := f.grantEnds(t); !slices.Equal(got, want) {
			t.Fatalf("grant ends after refunding the early renewal: %v", got)
		}
		if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND refund_hold_operation_id IS NOT NULL AND starts_at='2026-10-15T00:00:00Z'`) != 1 {
			t.Fatal("refunded early renewal kept a usable grant")
		}
		// A replayed refund leaves the restored end alone.
		refund(t, f, 1)
		if got := f.grantEnds(t); !slices.Equal(got, want) {
			t.Fatalf("grant ends after a replayed refund: %v", got)
		}
	})
	t.Run("conflict", func(t *testing.T) {
		f := newNativeFinancialFixture(t)
		f.receive(t, f.complete(t, 0, 1))
		renewal := renew(t, f, 1, "2026-10-15T00:00:00Z", "2026-11-15T00:00:00Z")
		// The same renewal delivered for another purchase identity is a conflict:
		// it holds the renewal grant and gives the predecessor its end back.
		raw, digest := evidenceBytes(t, renewal)
		if _, err := f.store.Receive(f.ctx, raw, digest, f.purchase.RequestKey+"-conflict"); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
			t.Fatalf("conflicting early renewal acknowledged: %v", err)
		}
		if got, want := f.grantEnds(t), []string{"2026-11-01T00:00:00.123456Z", "2026-11-15T00:00:00Z"}; !slices.Equal(got, want) {
			t.Fatalf("grant ends after a conflicting early renewal: %v", got)
		}
		if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND refund_hold_operation_id IS NOT NULL AND starts_at='2026-10-15T00:00:00Z'`) != 1 {
			t.Fatal("conflicting early renewal kept a usable grant")
		}
	})
	t.Run("double", func(t *testing.T) {
		f := newNativeFinancialFixture(t)
		f.receive(t, f.complete(t, 0, 1))
		renew(t, f, 1, "2026-10-15T00:00:00Z", "2026-11-15T00:00:00Z")
		renew(t, f, 2, "2026-10-20T00:00:00Z", "2026-11-20T00:00:00Z")
		if got, want := f.grantEnds(t), []string{"2026-10-15T00:00:00Z", "2026-10-20T00:00:00Z", "2026-11-20T00:00:00Z"}; !slices.Equal(got, want) {
			t.Fatalf("grant ends after two early renewals: %v", got)
		}
		if f.count(t, usableOverlaps) != 0 {
			t.Fatal("two early renewals overlapped paid allowances")
		}
		// The first successor is refunded while the second is still paid: the
		// first grant gets time back only up to the second successor start.
		refund(t, f, 1)
		if got, want := f.grantEnds(t), []string{"2026-10-20T00:00:00Z", "2026-10-20T00:00:00Z", "2026-11-20T00:00:00Z"}; !slices.Equal(got, want) {
			t.Fatalf("grant ends after refunding the first early renewal: %v", got)
		}
		if f.count(t, usableOverlaps) != 0 {
			t.Fatal("restored grant overlapped a usable successor")
		}
		// Once the second successor is refunded too, the first paid period is the
		// only one in good standing and runs to its original end again.
		refund(t, f, 2)
		if got, want := f.grantEnds(t), []string{"2026-11-01T00:00:00.123456Z", "2026-10-20T00:00:00Z", "2026-11-20T00:00:00Z"}; !slices.Equal(got, want) {
			t.Fatalf("grant ends after refunding both early renewals: %v", got)
		}
		if f.count(t, usableOverlaps) != 0 || f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND refund_hold_operation_id IS NULL`) != 1 {
			t.Fatal("refunded early renewals left more than the original grant usable")
		}
	})
}

// grantEnds lists the payer's grant ends in grant start order as UTC RFC 3339 text.
func (f *nativeFinancialFixture) grantEnds(t *testing.T) []string {
	t.Helper()
	rows, err := f.db.QueryContext(f.ctx, `SELECT expires_at FROM user_subscriptions WHERE user_id=$1 ORDER BY starts_at,id`, f.purchase.UserID)
	if err != nil {
		t.Fatal(err)
	}
	var ends []string
	for rows.Next() {
		var end time.Time
		if err := rows.Scan(&end); err != nil {
			t.Fatal(errors.Join(err, rows.Close()))
		}
		ends = append(ends, end.UTC().Format(time.RFC3339Nano))
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	return ends
}

// markedEnd tries one end change on the grant starting at start under the guard
// marker for that grant's own paid cycle, then rolls it back. It returns the
// guard's answer, so callers can probe the database rule without the Go path.
func (f *nativeFinancialFixture) markedEnd(t *testing.T, start, expression string) error {
	t.Helper()
	tx, err := f.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(f.ctx, `SELECT set_config($1,(SELECT native_paid_cycle_id FROM user_subscriptions WHERE user_id=$2 AND starts_at=$3),true)`, nativeGrantEndMarker, f.purchase.UserID, start); err != nil {
		t.Fatal(err)
	}
	_, err = tx.ExecContext(f.ctx, `UPDATE user_subscriptions SET expires_at=`+expression+` WHERE user_id=$1 AND starts_at=$2`, f.purchase.UserID, start)
	return err
}

// lifecycle builds an independent public subscription observation without a paid fact.
// Its original binding and verified provenance permit native status updates only;
// quota continues to require separately committed transaction completion evidence.
func (f *nativeFinancialFixture) lifecycle(t *testing.T, revision int64, version, status string, scheduled bool) *payment.NativeEvidenceEnvelope {
	t.Helper()
	fact := f.complete(t, 0, 1).Completion
	message := &payment.NativeEvidenceEnvelope{EnvelopeVersion: 1, SchemaVersion: 1, ProducerNamespace: f.producer, Scope: f.scope, Revision: revision, Kind: "subscription_complete", Flags: []string{}}
	message.Aggregate.Type, message.Aggregate.ID = "subscription", fact.ProviderSubscriptionRef
	identity, _ := json.Marshal([]any{f.producer, f.scope, message.Aggregate, revision})
	sum := sha256.Sum256(identity)
	message.MessageID = hex.EncodeToString(sum[:])
	var change any
	if scheduled {
		change = map[string]string{"action": "cancel", "effectiveAt": "2026-12-01T00:00:00.123456Z"}
	}
	message.Binding, _ = json.Marshal(map[string]any{
		"bindingId": fact.SubscriptionBasisID, "buyerId": fact.BuyerID,
		"originatingIntentId": fact.IntentID, "offer": fact.Offer, "providerSubscriptionRefs": []string{fact.ProviderSubscriptionRef},
	})
	message.Observation, _ = json.Marshal(map[string]any{
		"kind": "subscription", "subscriptionRef": fact.ProviderSubscriptionRef,
		"version": version, "status": map[string]any{"presence": "known", "value": status},
		"scheduledChange": map[string]any{"presence": "known", "value": change}, "source": fact.Source,
	})
	return message
}

// TestNativePaymentsLifecycleAndLateInitial preserves lifecycle ordering without
// allocating quota from active or canceled status alone. A renewal delivered
// before its initial paid transaction retains its own order and exact interval.
func TestNativePaymentsLifecycleAndLateInitial(t *testing.T) {
	f := newNativeFinancialFixture(t)
	first := f.lifecycle(t, 1, "2026-10-01T00:00:00.123456Z", "active", false)
	if receipt := f.receive(t, first); receipt.Disposition != "observed" {
		t.Fatal("valid lifecycle not observed")
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 0 {
		t.Fatal("active observation allocated quota")
	}
	f.receive(t, f.complete(t, 1, 1))
	f.receive(t, f.complete(t, 0, 1))
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 2 || f.count(t, `SELECT COUNT(*) FROM payment_orders WHERE user_id=$1`) != 2 {
		t.Fatal("late initial and early renewal lost distinct orders")
	}
	f.receive(t, f.lifecycle(t, 2, "2026-11-01T00:00:00.123456Z", "active", true))
	f.receive(t, f.lifecycle(t, 3, "2026-10-15T00:00:00.123456Z", "active", false))
	purchase, err := f.store.Current(f.ctx, f.purchase.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if purchase.State != "cancel_scheduled" || purchase.SubscriptionRevision != 2 || purchase.CancellationEffectiveAt == nil {
		t.Fatal("old lifecycle regressed cancellation")
	}
	if receipt := f.receive(t, f.lifecycle(t, 4, "2026-11-01T00:00:00.123456Z", "active", false)); receipt.Disposition != "held" {
		t.Fatal("equal-version conflict was selected")
	}
	f.receive(t, f.lifecycle(t, 5, "2026-12-01T00:00:00.123456Z", "canceled", false))
	purchase, err = f.store.Current(f.ctx, f.purchase.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if purchase.State != "canceled" || f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 2 {
		t.Fatal("cancellation changed existing paid grants")
	}
}

// TestNativePaymentsCalendarLengths preserves exact provider calendar bounds for
// February, leap February and thirty/thirty-one day periods. Native custody must
// not replace any retained paid interval with a fixed duration from arrival.
func TestNativePaymentsCalendarLengths(t *testing.T) {
	for _, sample := range []struct {
		name, start, end string
		days             int
	}{
		{"february28", "2025-02-01T00:00:00.123456Z", "2025-03-01T00:00:00.123456Z", 28},
		{"leap_february29", "2024-02-01T00:00:00.123456Z", "2024-03-01T00:00:00.123456Z", 29},
		{"april30", "2026-04-01T00:00:00.123456Z", "2026-05-01T00:00:00.123456Z", 30},
		{"january31", "2026-01-01T00:00:00.123456Z", "2026-02-01T00:00:00.123456Z", 31},
	} {
		t.Run(sample.name, func(t *testing.T) {
			f := newNativeFinancialFixture(t)
			message := f.complete(t, 0, 1)
			message.Completion.Lines[0].Period = &payment.NativePaidInterval{StartsAt: sample.start, EndsAt: sample.end}
			if receipt := f.receive(t, message); receipt.Disposition != "applied" {
				t.Fatal("qualified calendar interval held")
			}
			var start, end, anchor time.Time
			if err := f.db.QueryRowContext(f.ctx, `SELECT starts_at,expires_at,monthly_window_start FROM user_subscriptions WHERE user_id=$1`, f.purchase.UserID).Scan(&start, &end, &anchor); err != nil {
				t.Fatal(err)
			}
			wantStart, _ := time.Parse(time.RFC3339Nano, sample.start)
			wantEnd, _ := time.Parse(time.RFC3339Nano, sample.end)
			if !start.Equal(wantStart) || !end.Equal(wantEnd) || !anchor.Equal(start) || end.Sub(start) != time.Duration(sample.days)*24*time.Hour {
				t.Fatal("paid calendar bounds changed")
			}
		})
	}
}

// TestNativePaymentsPastDueDoesNotRenew preserves the original grant and consumed
// usage after a failed renewal observation. Delinquent lifecycle state cannot
// create another order, reset usage or allocate a renewed monthly allowance.
func TestNativePaymentsPastDueDoesNotRenew(t *testing.T) {
	f := newNativeFinancialFixture(t)
	f.receive(t, f.complete(t, 0, 1))
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=3 WHERE user_id=$1`, f.purchase.UserID); err != nil {
		t.Fatal(err)
	}
	if receipt := f.receive(t, f.lifecycle(t, 1, "2026-11-01T00:00:00.123456Z", "past_due", false)); receipt.Disposition != "observed" {
		t.Fatal("delinquent observation not retained")
	}
	purchase, err := f.store.Current(f.ctx, f.purchase.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if purchase.State != "past_due" || f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`) != 1 || f.count(t, `SELECT COUNT(*) FROM payment_orders WHERE user_id=$1`) != 1 {
		t.Fatal("failed renewal created another paid effect")
	}
	var used, limit float64
	if err := f.db.QueryRowContext(f.ctx, `SELECT monthly_usage_usd,monthly_limit_usd FROM user_subscriptions WHERE user_id=$1`, f.purchase.UserID).Scan(&used, &limit); err != nil {
		t.Fatal(err)
	}
	if used != 3 || limit != 10 {
		t.Fatal("failed renewal changed paid allowance or usage")
	}
}

// manualCompletion models the independent SDK's authenticated fixed-quote evidence without a fabricated subscription or paid line.
func (f *nativeFinancialFixture) manualCompletion(t *testing.T, index int, revision int64) *payment.NativeEvidenceEnvelope {
	t.Helper()
	message := f.complete(t, index, revision)
	message.Completion.Classification = "one_time"
	message.Completion.SubscriptionBasisID = ""
	message.Completion.ProviderSubscriptionRef = ""
	message.Completion.Lines = []payment.NativeCompletionLine{}
	message.Completion.Source.Kind = "authenticated_api"
	return message
}

// expireManualCycleForTest advances only the isolated fixture's paid interval without weakening the production immutability trigger.
func expireManualCycleForTest(t *testing.T, f *nativeFinancialFixture) {
	t.Helper()
	tx, err := f.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(f.ctx, `ALTER TABLE user_subscriptions DISABLE TRIGGER gettok_guard_native_paid_grant`); err != nil {
		t.Fatal(err)
	}
	// Keep the historical fixture a full calendar month so revised evidence
	// still reconciles against the same retained boundaries.
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month()-2, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	if _, err := tx.ExecContext(f.ctx, `UPDATE gettok_native_paid_cycles SET starts_at=$2,ends_at=$3 WHERE purchase_id=$1`, f.purchase.ID, start, end); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(f.ctx, `UPDATE user_subscriptions SET starts_at=$2,monthly_window_start=$2,expires_at=$3
WHERE native_paid_cycle_id=(SELECT id FROM gettok_native_paid_cycles WHERE purchase_id=$1)`, f.purchase.ID, start, end); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(f.ctx, `ALTER TABLE user_subscriptions ENABLE TRIGGER gettok_guard_native_paid_grant`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// endManualCycleForTest moves the fixture's running one-time period so it ends at end,
// keeping its calendar month and the production immutability trigger outside this fixture.
func endManualCycleForTest(t *testing.T, f *nativeFinancialFixture, end time.Time) {
	t.Helper()
	placeManualCycleForTest(t, f, f.purchase.ID, end.AddDate(0, -1, 0), end)
}

// placeManualCycleForTest moves one purchase's paid one-time period and its grant to [start, end).
// The paid-grant trigger is disabled and enabled again in one transaction that locks the table,
// so no other writer ever runs without it.
func placeManualCycleForTest(t *testing.T, f *nativeFinancialFixture, purchaseID string, start, end time.Time) {
	t.Helper()
	tx, err := f.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, statement := range []string{
		`ALTER TABLE user_subscriptions DISABLE TRIGGER gettok_guard_native_paid_grant`,
		`UPDATE gettok_native_paid_cycles SET starts_at=$2,ends_at=$3 WHERE purchase_id=$1`,
		`UPDATE user_subscriptions SET starts_at=$2,monthly_window_start=$2,expires_at=$3
WHERE native_paid_cycle_id=(SELECT id FROM gettok_native_paid_cycles WHERE purchase_id=$1)`,
		`ALTER TABLE user_subscriptions ENABLE TRIGGER gettok_guard_native_paid_grant`,
	} {
		args := []any{purchaseID, start, end}
		if strings.HasPrefix(statement, "ALTER") {
			args = nil
		}
		if _, err := tx.ExecContext(f.ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// TestNativePaymentsManualCustody verifies one paid cycle, exact repeat delivery and duplicate-payment hold in PostgreSQL.
// A different provider cannot occupy the payer while the original paid interval remains active.
func TestNativePaymentsManualCustody(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	message := f.manualCompletion(t, 0, 1)
	if got := f.receive(t, message); got.Disposition != "applied" {
		t.Fatalf("manual first payment: %+v", got)
	}
	if got := f.receive(t, message); got.Disposition != "applied" {
		t.Fatalf("manual duplicate: %+v", got)
	}
	if got := f.receive(t, f.manualCompletion(t, 0, 2)); got.Disposition != "applied" {
		t.Fatalf("manual repeated revision: %+v", got)
	}
	if got := f.receive(t, f.manualCompletion(t, 1, 1)); got.Disposition != "held" {
		t.Fatalf("manual different transaction: %+v", got)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 1 {
		t.Fatalf("manual grants: %d", got)
	}
	var start, end time.Time
	var stream sql.NullString
	if err := f.db.QueryRowContext(f.ctx, `SELECT starts_at,ends_at,provider_subscription_ref FROM gettok_native_paid_cycles WHERE purchase_id=$1`, f.purchase.ID).Scan(&start, &end, &stream); err != nil {
		t.Fatal(err)
	}
	if stream.Valid || end.Sub(start) < 27*24*time.Hour || end.Sub(start) > 32*24*time.Hour {
		t.Fatalf("manual cycle: %s %s %+v", start, end, stream)
	}
	other := f.scope
	other.Provider = "paddle"
	store, err := NewNativeStore(f.db, other, "paddle-"+f.producer)
	if err != nil {
		t.Fatal(err)
	}
	catalog := f.purchase.Catalog
	catalog.Offer.Profile = "monthly"
	catalog.Offer.FixedQuote = nil
	catalog.Offer.Lines = []payment.NativeOfferLine{{ProviderPriceRef: "price-fixture", BenefitSlotID: "native_allowance", Quantity: 1}}
	if _, err := store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-other", other, catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("concurrent collection allowed: %v", err)
	}
	expireManualCycleForTest(t, f)
	if got := f.receive(t, f.manualCompletion(t, 2, 1)); got.Disposition != "held" {
		t.Fatalf("late manual payment: %+v", got)
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-after-held", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("held duplicate or late payment released the payer slot: %v", err)
	}
}

// TestNativePaymentsSimulatedCollectionRequiresOptIn keeps the payment host's sandbox
// simulation flag from granting by itself. A receipt whose collection the sandbox only
// simulated is held unless this store opted in, and the opt-in exists only for the
// NOWPayments sandbox transfer policy. An admitted grant leaves an audit line.
func TestNativePaymentsSimulatedCollectionRequiresOptIn(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	paddle := f.scope
	paddle.Provider = "paddle"
	production := f.scope
	production.Environment = "production"
	for name, build := range map[string]func() (*NativeStore, error){
		"synthetic transfers": func() (*NativeStore, error) {
			return NewNativeStore(f.db, f.scope, f.producer, WithSimulatedSandboxCollection())
		},
		"another provider": func() (*NativeStore, error) {
			return NewNativeStore(f.db, paddle, f.producer, WithTransferPolicy(payment.NativeTransferSandboxTron), WithSimulatedSandboxCollection())
		},
		"production": func() (*NativeStore, error) {
			return NewNativeStore(f.db, production, f.producer, WithTransferPolicy(payment.NativeTransferSandboxTron), WithSimulatedSandboxCollection())
		},
	} {
		if _, err := build(); !errors.Is(err, payment.ErrNativePurchaseConflict) {
			t.Fatalf("%s admitted simulated collection: %v", name, err)
		}
	}

	simulated := f.manualCompletion(t, 0, 1)
	simulated.Completion.Source.APIProfile = "nowpayments-direct-sandbox-simulated-v1"
	if got := f.receive(t, simulated); got.Disposition != "held" {
		t.Fatalf("simulated collection granted without opt-in: %+v", got)
	}
	var reason string
	if err := f.db.QueryRowContext(f.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id=$2`, f.producer, simulated.MessageID).Scan(&reason); err != nil || reason != "simulated_collection_disabled" {
		t.Fatalf("simulated receipt reason=%q err=%v", reason, err)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 0 {
		t.Fatalf("simulated collection created %d grants", got)
	}

	var audit bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
	defer slog.SetDefault(previous)
	opted, err := NewNativeStore(f.db, f.scope, f.producer, WithTransferPolicy(payment.NativeTransferSandboxTron), WithSimulatedSandboxCollection())
	if err != nil {
		t.Fatal(err)
	}
	revised := f.manualCompletion(t, 0, 2)
	revised.Completion.Source.APIProfile = "nowpayments-direct-sandbox-simulated-v1"
	raw, digest := evidenceBytes(t, revised)
	got, err := opted.Receive(f.ctx, raw, digest, f.purchase.RequestKey)
	if err != nil || got.Disposition != "applied" {
		t.Fatalf("opted-in sandbox evaluation refused simulated collection: %+v %v", got, err)
	}
	if !strings.Contains(audit.String(), "sandbox-simulated collection") || !strings.Contains(audit.String(), f.purchase.ID) {
		t.Fatalf("simulated grant left no audit line: %s", audit.String())
	}
}

// heldReceiptsListed counts the rows that the held receipts query in
// docs/operations/native_gettok_subscriptions.md lists for one provider transaction. The query text
// is copied from the runbook unchanged.
func heldReceiptsListed(t *testing.T, f *nativeFinancialFixture, transaction string) int {
	t.Helper()
	var listed int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM (
SELECT r.aggregate_id AS transaction_ref, r.reason, p.id AS purchase_id, p.state, r.created_at
FROM gettok_native_payment_receipts r
LEFT JOIN gettok_native_purchases p ON p.financial_scope = r.financial_scope
 AND (p.request_key = r.purchase_key OR p.checkout_transaction_ref = r.aggregate_id)
WHERE r.disposition = 'held' AND r.aggregate_type = 'transaction'
  AND r.reason NOT IN ('adverse_unfunded', 'awaiting_initial_cycle')
  AND NOT (r.reason = 'purchase_correlation_unavailable' AND r.purchase_key = '' AND EXISTS (
    SELECT 1 FROM gettok_native_payment_receipts a
    WHERE a.financial_scope = r.financial_scope AND a.aggregate_type = 'transaction'
      AND a.aggregate_id = r.aggregate_id AND a.disposition = 'applied'))
ORDER BY r.created_at DESC) q WHERE q.transaction_ref = $1`, transaction).Scan(&listed); err != nil {
		t.Fatal(err)
	}
	return listed
}

// TestNativePaymentsManualRenewalIgnoresUncorrelatedReadOfPaidPayment follows the NOWPayments sandbox
// run: right after checkout the provider's read of the waiting payment reaches GetTok without a purchase
// key, because the payment host attaches the key only to paid facts, and is held as
// purchase_correlation_unavailable. Until the payment is applied the operator query lists that read as
// the only trace of the payment. After the keyed completion of the same payment is applied, the read
// holds nothing to review, so the running period must offer its advance renewal in the view and in
// Prepare and the operator query must leave it out. Keyless adverse evidence for the payment keeps the
// renewal closed (TestNativePaymentsManualRenewalClosedUnderReview), and so does a paid fact without a key.
func TestNativePaymentsManualRenewalIgnoresUncorrelatedReadOfPaidPayment(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	transaction := f.manualTransaction(f.purchase)
	f.checkout(t, f.purchase, transaction)
	if got := f.receiveRead(t, transaction, 1, []string{"unsupported"}); got.Disposition != "held" {
		t.Fatalf("keyless read of the waiting payment: %+v", got)
	}
	var reason string
	if err := f.db.QueryRowContext(f.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE aggregate_id=$1`, transaction).Scan(&reason); err != nil ||
		reason != "purchase_correlation_unavailable" {
		t.Fatalf("keyless read held for %q %v", reason, err)
	}
	if got := heldReceiptsListed(t, f, transaction); got != 1 {
		t.Fatalf("held receipts query lists %d receipts of a payment that was never applied", got)
	}
	if got := f.receive(t, f.checkoutCompletion(t, f.purchase, 0, 2)); got.Disposition != "applied" {
		t.Fatalf("keyed payment: %+v", got)
	}
	end := time.Now().UTC().Add(3 * 24 * time.Hour).Truncate(time.Microsecond)
	endManualCycleForTest(t, f, end)
	current, err := f.store.Current(f.ctx, f.purchase.UserID)
	if err != nil || current.ID != f.purchase.ID || current.RenewalOpensAt == nil ||
		!current.RenewalOpensAt.Equal(end.Add(-payment.NativeManualRenewalWindow)) {
		t.Fatalf("an uncorrelated read of the paid payment closed the renewal: %+v %v", current, err)
	}
	if got := heldReceiptsListed(t, f, transaction); got != 0 {
		t.Fatalf("held receipts query lists %d receipts of a paid payment", got)
	}
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-next", f.scope, f.purchase.Catalog)
	if err != nil || next.State != "pending" {
		t.Fatalf("advance renewal refused: %+v %v", next, err)
	}

	// A paid fact for the same payment that arrives without the purchase key is not a routine read.
	keyless := newNativeFinancialProfileFixture(t, "one_time")
	paid := keyless.manualTransaction(keyless.purchase)
	keyless.checkout(t, keyless.purchase, paid)
	if got := keyless.receive(t, keyless.checkoutCompletion(t, keyless.purchase, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("keyed payment: %+v", got)
	}
	raw, digest := evidenceBytes(t, keyless.checkoutCompletion(t, keyless.purchase, 0, 2))
	if got, err := keyless.store.Receive(keyless.ctx, raw, digest, ""); err != nil || got.Disposition != "held" {
		t.Fatalf("keyless paid fact: %+v %v", got, err)
	}
	if err := keyless.db.QueryRowContext(keyless.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE aggregate_id=$1 AND revision=2`, paid).Scan(&reason); err != nil ||
		reason != "uncorrelated_paid_evidence" {
		t.Fatalf("keyless paid fact held for %q %v", reason, err)
	}
	endManualCycleForTest(t, keyless, end)
	if current, err := keyless.store.Current(keyless.ctx, keyless.purchase.UserID); err != nil || current.RenewalOpensAt != nil {
		t.Fatalf("a keyless paid fact left the renewal open: %+v %v", current, err)
	}
	if got := heldReceiptsListed(t, keyless, paid); got != 1 {
		t.Fatalf("held receipts query lists %d keyless paid facts", got)
	}
}

// TestNativePaymentsManualAdvanceRenewal lets a payer pay the next one-time period during the
// last NativeManualRenewalWindow of the running one. The new period starts exactly where the
// running one ends, so there is no gap and no overlap, and only one advance purchase can wait.
func TestNativePaymentsManualAdvanceRenewal(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	if got := f.receive(t, f.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("manual first payment: %+v", got)
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-early", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("renewal opened a month early: %v", err)
	}
	end := time.Now().UTC().Add(3 * 24 * time.Hour).Truncate(time.Microsecond)
	endManualCycleForTest(t, f, end)
	running, err := f.store.FindRequest(f.ctx, f.purchase.UserID, f.purchase.RequestKey)
	if err != nil || running.State != "active" || running.RenewalOpensAt == nil || !running.RenewalOpensAt.Equal(end.Add(-payment.NativeManualRenewalWindow)) {
		t.Fatalf("running purchase renewal window: %+v %v", running, err)
	}
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-next", f.scope, f.purchase.Catalog)
	if err != nil || next.State != "pending" {
		t.Fatalf("advance renewal refused inside the window: %+v %v", next, err)
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-third", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("second advance purchase admitted: %v", err)
	}
	var renews sql.NullString
	if err := f.db.QueryRowContext(f.ctx, `SELECT renews_purchase_id FROM gettok_native_purchases WHERE id=$1`, next.ID).Scan(&renews); err != nil || renews.String != f.purchase.ID {
		t.Fatalf("advance purchase does not name the running one: %+v %v", renews, err)
	}

	nextFixture := *f
	nextFixture.purchase = next
	paid := nextFixture.manualCompletion(t, 1, 1)
	paid.Completion.IntentID = "intent-" + next.ID
	if got := nextFixture.receive(t, paid); got.Disposition != "applied" {
		t.Fatalf("advance payment: %+v", got)
	}
	var start, stop time.Time
	if err := f.db.QueryRowContext(f.ctx, `SELECT starts_at,ends_at FROM gettok_native_paid_cycles WHERE purchase_id=$1`, next.ID).Scan(&start, &stop); err != nil {
		t.Fatal(err)
	}
	if !start.Equal(end) || stop.Sub(start) < 27*24*time.Hour || stop.Sub(start) > 32*24*time.Hour {
		t.Fatalf("advance period %s-%s does not follow %s", start, stop, end)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions a JOIN user_subscriptions b ON a.user_id=b.user_id AND a.id<b.id
WHERE a.user_id=$1 AND a.starts_at<b.expires_at AND b.starts_at<a.expires_at`); got != 0 {
		t.Fatalf("advance renewal overlaps the running grant %d times", got)
	}
	if got := nextFixture.receive(t, paid); got.Disposition != "applied" {
		t.Fatalf("advance payment replay: %+v", got)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 2 {
		t.Fatalf("advance renewal grants: %d", got)
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-after", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("a paid advance period left the payer open for a third: %v", err)
	}
	if current, err := f.store.Current(f.ctx, f.purchase.UserID); err != nil || current.ID != next.ID || current.Renewal != nil {
		t.Fatalf("a paid advance period is not the current purchase: %+v %v", current, err)
	}
}

// TestNativePaymentsManualAbandonedAdvanceRenewal keeps an unpaid advance purchase from hiding the
// running period or holding the payer forever. The view shows the running period with its latest
// unpaid follower attached. A follower that expires unpaid, or that an operator releases, reopens
// the renewal; after the running period ends the payer can buy again; and a late deposit for the
// abandoned follower stays held and never grants.
func TestNativePaymentsManualAbandonedAdvanceRenewal(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	if got := f.receive(t, f.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("manual first payment: %+v", got)
	}
	endManualCycleForTest(t, f, time.Now().UTC().Add(3*24*time.Hour).Truncate(time.Microsecond))
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-next", f.scope, f.purchase.Catalog)
	if err != nil || next.State != "pending" {
		t.Fatalf("advance renewal: %+v %v", next, err)
	}
	// The follower pays with the fixture's second transaction, so a later completion can reuse it.
	nextTransaction := fmt.Sprintf("txn_%026d", f.purchase.UserID*100+2)
	f.checkout(t, next, nextTransaction)
	current, err := f.store.Current(f.ctx, f.purchase.UserID)
	if err != nil || current.ID != f.purchase.ID || current.State != "active" || current.PaidUntil == nil || current.RenewalOpensAt != nil ||
		current.Renewal == nil || current.Renewal.ID != next.ID || current.Renewal.CheckoutTransfer == nil {
		t.Fatalf("an unpaid follower hid the running period: %+v %v", current, err)
	}

	if got := f.receiveAdverseRead(t, nextTransaction, 1, true); got.Disposition != "held" {
		t.Fatalf("unpaid expiry of the follower: %+v", got)
	}
	if state := f.purchaseState(t, next.ID); state != "expired" {
		t.Fatalf("abandoned follower state %q", state)
	}
	current, err = f.store.Current(f.ctx, f.purchase.UserID)
	if err != nil || current.ID != f.purchase.ID || current.RenewalOpensAt == nil ||
		current.Renewal == nil || current.Renewal.ID != next.ID || current.Renewal.State != "expired" {
		t.Fatalf("an expired follower kept the renewal closed: %+v %v", current, err)
	}

	// A second follower that never hears from the provider is released by an operator.
	stuck, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-stuck", f.scope, f.purchase.Catalog)
	if err != nil || stuck.State != "pending" {
		t.Fatalf("renewal after an expired follower: %+v %v", stuck, err)
	}
	if previous, err := ReleaseNativeOneTime(f.ctx, f.db, stuck.ID, "ops", "buyer abandoned the renewal"); err != nil || previous != "pending" {
		t.Fatalf("release of a stuck follower: %q %v", previous, err)
	}
	if current, err = f.store.Current(f.ctx, f.purchase.UserID); err != nil || current.ID != f.purchase.ID || current.RenewalOpensAt == nil ||
		current.Renewal == nil || current.Renewal.ID != stuck.ID || current.Renewal.State != "expired" {
		t.Fatalf("a released follower kept the renewal closed: %+v %v", current, err)
	}

	// The running period ends and the payer buys again.
	expireManualCycleForTest(t, f)
	again, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-again", f.scope, f.purchase.Catalog)
	if err != nil || again.State != "pending" {
		t.Fatalf("payer cannot buy after the running period ended: %+v %v", again, err)
	}

	// A late deposit for the abandoned follower: funded adverse evidence, then a clean completion.
	if got := f.receiveAdverseRead(t, nextTransaction, 2, false); got.Disposition != "held" {
		t.Fatalf("late deposit for the abandoned follower: %+v", got)
	}
	nextFixture := *f
	nextFixture.purchase = next
	// The follower's own checkout intent, so the earlier adverse evidence is what holds it.
	nextFixture.receiveHeld(t, nextFixture.checkoutCompletion(t, next, 1, 3), "adverse_evidence")
	if state := f.purchaseState(t, next.ID); state != "expired" {
		t.Fatalf("late deposit moved the abandoned follower to %q", state)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 1 {
		t.Fatalf("late deposit granted: %d paid grants", got)
	}
}

// TestNativePaymentsManualRenewalClosedUnderReview offers no advance renewal for a running period
// whose payment waits for review, in both the purchase view and Prepare. Keyless adverse evidence
// for the paid transaction also puts a refund hold on the grant. A second payment under the same
// purchase key leaves the grant untouched and only retains a held duplicate_payment receipt, so
// that receipt alone has to close the renewal.
func TestNativePaymentsManualRenewalClosedUnderReview(t *testing.T) {
	for name, review := range map[string]func(*testing.T, *nativeFinancialFixture){
		"adverse evidence": func(t *testing.T, f *nativeFinancialFixture) {
			if got := f.receiveAdverseRead(t, f.manualTransaction(f.purchase), 2, false); got.Disposition != "held" {
				t.Fatalf("adverse evidence for the paid period: %+v", got)
			}
		},
		"duplicate payment": func(t *testing.T, f *nativeFinancialFixture) {
			f.receiveHeld(t, f.manualCompletion(t, 1, 1), "duplicate_payment")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newNativeFinancialProfileFixture(t, "one_time")
			if got := f.receive(t, f.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
				t.Fatalf("manual first payment: %+v", got)
			}
			endManualCycleForTest(t, f, time.Now().UTC().Add(3*24*time.Hour).Truncate(time.Microsecond))
			if running, err := f.store.FindRequest(f.ctx, f.purchase.UserID, f.purchase.RequestKey); err != nil || running.RenewalOpensAt == nil {
				t.Fatalf("renewal closed before any review: %+v %v", running, err)
			}
			review(t, f)
			if running, err := f.store.FindRequest(f.ctx, f.purchase.UserID, f.purchase.RequestKey); err != nil || running.RenewalOpensAt != nil {
				t.Fatalf("renewal offered under review: %+v %v", running, err)
			}
			if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-next", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
				t.Fatalf("advance renewal admitted under review: %v", err)
			}
		})
	}
}

// TestNativePaymentsManualRenewalOccupiedByHeldPredecessor keeps the purchase view and Prepare in
// agreement when an earlier period of the payer is still under review. A paid advance period
// follows a period whose payment then gets keyless adverse evidence; the refund hold keeps that
// earlier purchase active after its period ends, so it still occupies the payer. When the paid
// follower reaches its own renewal window, the view must not offer a renewal that Prepare refuses.
func TestNativePaymentsManualRenewalOccupiedByHeldPredecessor(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	if got := f.receive(t, f.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("manual first payment: %+v", got)
	}
	endManualCycleForTest(t, f, time.Now().UTC().Add(3*24*time.Hour).Truncate(time.Microsecond))
	next := f.payAdvanceRenewal(t, f.purchase.RequestKey+"-next", 1)
	if got := f.receiveAdverseRead(t, f.manualTransaction(f.purchase), 2, false); got.Disposition != "held" {
		t.Fatalf("adverse evidence for the earlier period: %+v", got)
	}

	// Both periods move back so the earlier one has ended and the follower ends in three days.
	end := time.Now().UTC().Add(3 * 24 * time.Hour).Truncate(time.Microsecond)
	placeManualCycleForTest(t, f, next.ID, end.AddDate(0, -1, 0), end)
	placeManualCycleForTest(t, f, f.purchase.ID, end.AddDate(0, -2, 0), end.AddDate(0, -1, 0))
	if state := f.purchaseState(t, f.purchase.ID); state != "active" {
		t.Fatalf("held earlier purchase is %q", state)
	}
	if current, err := f.store.Current(f.ctx, f.purchase.UserID); err != nil || current.ID != next.ID || current.RenewalOpensAt != nil {
		t.Fatalf("renewal offered while a held purchase occupies the payer: %+v %v", current, err)
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-third", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("advance renewal admitted while a held purchase occupies the payer: %v", err)
	}
}

// TestNativePaymentsManualRenewalKeepsChainMonthEnd pays a third period in advance after the
// chain [Dec 31, Jan 31) and [Jan 31, Feb 28). The third period must end on March 31 at the
// chain's time of day. Anchoring on the third period's own start would end it on March 28.
// Before that, the view must offer the second link its renewal although the first purchase still
// reads active in the database after its period ended, exactly as Prepare admits it.
func TestNativePaymentsManualRenewalKeepsChainMonthEnd(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	if got := f.receive(t, f.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("manual first payment: %+v", got)
	}
	end := time.Now().UTC().Add(3 * 24 * time.Hour).Truncate(time.Microsecond)
	endManualCycleForTest(t, f, end)
	second := f.payAdvanceRenewal(t, f.purchase.RequestKey+"-second", 1)
	// The second period must be running and end soon before the third can be bought.
	placeManualCycleForTest(t, f, second.ID, end.AddDate(0, -1, 0), end)
	placeManualCycleForTest(t, f, f.purchase.ID, end.AddDate(0, -2, 0), end.AddDate(0, -1, 0))
	if current, err := f.store.Current(f.ctx, f.purchase.UserID); err != nil || current.ID != second.ID || current.RenewalOpensAt == nil {
		t.Fatalf("view did not offer the second link its renewal: %+v %v", current, err)
	}
	third, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-third", f.scope, f.purchase.Catalog)
	if err != nil || third.State != "pending" {
		t.Fatalf("advance renewal of the second period: %+v %v", third, err)
	}

	// Dates far in the future keep the chain ahead of the clock, so the third period starts
	// where the second one ends. 2099 is not a leap year.
	at := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 10, 30, 0, 123456000, time.UTC)
	}
	placeManualCycleForTest(t, f, f.purchase.ID, at(2098, time.December, 31), at(2099, time.January, 31))
	placeManualCycleForTest(t, f, second.ID, at(2099, time.January, 31), at(2099, time.February, 28))
	thirdFixture := *f
	thirdFixture.purchase = third
	paid := thirdFixture.manualCompletion(t, 2, 1)
	paid.Completion.IntentID = "intent-" + third.ID
	if got := thirdFixture.receive(t, paid); got.Disposition != "applied" {
		t.Fatalf("advance payment of the third period: %+v", got)
	}
	var start, stop time.Time
	if err := f.db.QueryRowContext(f.ctx, `SELECT starts_at,ends_at FROM gettok_native_paid_cycles WHERE purchase_id=$1`, third.ID).Scan(&start, &stop); err != nil {
		t.Fatal(err)
	}
	if !start.Equal(at(2099, time.February, 28)) || !stop.Equal(at(2099, time.March, 31)) {
		t.Fatalf("third period %s-%s, want %s-%s", start, stop, at(2099, time.February, 28), at(2099, time.March, 31))
	}
}

// payAdvanceRenewal buys the next one-time period of the fixture's payer under key and pays it with
// the fixture's transaction index. The payer's running period must already be inside its renewal
// window; the returned purchase is the paid follower.
func (f *nativeFinancialFixture) payAdvanceRenewal(t *testing.T, key string, index int) *payment.NativePurchase {
	t.Helper()
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, key, f.scope, f.purchase.Catalog)
	if err != nil || next.State != "pending" {
		t.Fatalf("advance renewal: %+v %v", next, err)
	}
	nextFixture := *f
	nextFixture.purchase = next
	paid := nextFixture.manualCompletion(t, index, 1)
	paid.Completion.IntentID = "intent-" + next.ID
	if got := nextFixture.receive(t, paid); got.Disposition != "applied" {
		t.Fatalf("advance payment: %+v", got)
	}
	return next
}

// manualTransaction names the provider transaction of the fixture's first one-time payment.
func (f *nativeFinancialFixture) manualTransaction(purchase *payment.NativePurchase) string {
	return fmt.Sprintf("txn_%026d", purchase.UserID*100+1)
}

// checkout retains the transfer instruction and the provider transaction it names, as the host returns them.
func (f *nativeFinancialFixture) checkout(t *testing.T, purchase *payment.NativePurchase, transaction string) {
	t.Helper()
	if err := f.store.SaveCheckout(f.ctx, *purchase, payment.NativeCheckout{
		State: "succeeded", IntentID: "intent-" + purchase.ID, TransactionRef: transaction,
		Transfer: &payment.NativeTransfer{Address: "syntheticTRONaddress123456789", Asset: "usdttrc20", Amount: "10.00"},
	}); err != nil {
		t.Fatal(err)
	}
}

// checkoutCompletion is the clean paid fact for a purchase saved by checkout: it carries the SDK
// intent the checkout retained, so only the guard under test can hold it, never an identity mismatch.
func (f *nativeFinancialFixture) checkoutCompletion(t *testing.T, purchase *payment.NativePurchase, index int, revision int64) *payment.NativeEvidenceEnvelope {
	t.Helper()
	message := f.manualCompletion(t, index, revision)
	message.Completion.IntentID = "intent-" + purchase.ID
	return message
}

// receiveHeld delivers a message that must be held for exactly the given receipt reason.
func (f *nativeFinancialFixture) receiveHeld(t *testing.T, message *payment.NativeEvidenceEnvelope, reason string) {
	t.Helper()
	if got := f.receive(t, message); got.Disposition != "held" {
		t.Fatalf("message %s was not held: %+v", message.MessageID, got)
	}
	var stored string
	if err := f.db.QueryRowContext(f.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id=$2`,
		f.producer, message.MessageID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != reason {
		t.Fatalf("message %s held for %q, want %q", message.MessageID, stored, reason)
	}
}

// receiveAdverseRead delivers the message the SDK publishes for adverse evidence that has no completion,
// such as an expired or short payment: kind complete with flags only, and therefore no purchase key from
// the host. unfunded adds the SDK mark of a payment that expired with nothing received.
func (f *nativeFinancialFixture) receiveAdverseRead(t *testing.T, transaction string, revision int64, unfunded bool) payment.NativeEvidenceReceipt {
	t.Helper()
	flags := []string{"unsupported", "pending_adverse"}
	if unfunded {
		flags = []string{"unfunded_terminal", "unsupported", "pending_adverse"}
	}
	return f.receiveRead(t, transaction, revision, flags)
}

// receiveRead delivers a keyless SDK read of one transaction without a completion, carrying only the given flags.
func (f *nativeFinancialFixture) receiveRead(t *testing.T, transaction string, revision int64, flags []string) payment.NativeEvidenceReceipt {
	t.Helper()
	receipt, err := f.deliverRead(t, transaction, revision, flags, "")
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

// deliverRead sends one SDK read of a transaction without a completion under the given purchase key and
// returns the store's answer, so a test can also check a refused delivery.
func (f *nativeFinancialFixture) deliverRead(t *testing.T, transaction string, revision int64, flags []string, key string) (payment.NativeEvidenceReceipt, error) {
	t.Helper()
	aggregate := map[string]string{"type": "transaction", "id": transaction}
	identity, err := json.Marshal([]any{f.producer, f.scope, aggregate, revision})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(identity)
	raw, err := json.Marshal(map[string]any{
		"envelopeVersion": 1, "schemaVersion": 1, "producerNamespace": f.producer, "scope": f.scope,
		"aggregate": aggregate, "revision": revision, "messageId": hex.EncodeToString(sum[:]),
		"kind": "complete", "adjustments": []any{}, "flags": flags,
	})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	return f.store.Receive(f.ctx, raw, hex.EncodeToString(digest[:]), key)
}

// purchaseState reads the persisted state of one native purchase.
func (f *nativeFinancialFixture) purchaseState(t *testing.T, id string) string {
	t.Helper()
	var state string
	if err := f.db.QueryRowContext(f.ctx, `SELECT state FROM gettok_native_purchases WHERE id=$1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

// TestNativePaymentsManualAdverseHoldsPurchase holds a one-time purchase whose own payment
// failed or arrived short, using the keyless message the SDK publishes for such evidence. The
// checkout's transaction finds the purchase, the buyer no longer sees a payable transfer request,
// the refresh worker stops reading it, a later clean read still cannot grant, the payer slot stays
// reserved for the operator's decision, and the runbook query lists it.
func TestNativePaymentsManualAdverseHoldsPurchase(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	var audit bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
	defer slog.SetDefault(previous)
	transaction := f.manualTransaction(f.purchase)
	f.checkout(t, f.purchase, transaction)
	if got := f.receiveAdverseRead(t, transaction, 1, false); got.Disposition != "held" || got.UserID != f.purchase.UserID {
		t.Fatalf("adverse one-time evidence: %+v", got)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "held" {
		t.Fatalf("one-time purchase state=%q", state)
	}
	if !strings.Contains(audit.String(), "held for operator review") || !strings.Contains(audit.String(), f.purchase.ID) {
		t.Fatalf("held purchase left no audit line: %s", audit.String())
	}
	pending, err := f.store.PendingCollection(f.ctx, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, purchase := range pending {
		if purchase.ID == f.purchase.ID {
			t.Fatal("held purchase stayed in the refresh queue")
		}
	}
	// A clean read for the same payment is held by the earlier adverse evidence.
	f.receiveHeld(t, f.checkoutCompletion(t, f.purchase, 0, 2), "adverse_evidence")
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 0 {
		t.Fatalf("held one-time purchase granted %d periods", got)
	}
	// A later expiry of the same payment does not release funds that arrived short.
	if got := f.receiveAdverseRead(t, transaction, 3, true); got.Disposition != "held" {
		t.Fatalf("expiry after a short payment: %+v", got)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "held" {
		t.Fatalf("an expiry released a purchase that received funds: %q", state)
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-retry", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("held purchase released the payer slot without review: %v", err)
	}
	// The runbook query in docs/operations/native_gettok_subscriptions.md.
	var listed string
	if err := f.db.QueryRowContext(f.ctx, `SELECT p.id
FROM gettok_native_purchases p
JOIN gettok_native_payment_receipts r ON r.financial_scope = p.financial_scope
 AND r.aggregate_type = 'transaction'
 AND (p.request_key = r.purchase_key OR p.checkout_transaction_ref = r.aggregate_id)
WHERE p.state = 'held' AND p.offer->>'profile' = 'one_time' AND r.disposition = 'held' AND p.user_id = $1
GROUP BY p.id`, f.purchase.UserID).Scan(&listed); err != nil || listed != f.purchase.ID {
		t.Fatalf("runbook query missed the held purchase: %q %v", listed, err)
	}
}

// TestNativePaymentsManualUnpaidExpiryReleasesPurchase releases a one-time purchase whose payment
// the provider expired with nothing received. The payer can buy again at once, the release is in
// the payment audit log, and a late deposit for the old checkout stays held and never grants.
func TestNativePaymentsManualUnpaidExpiryReleasesPurchase(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	var audit bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
	defer slog.SetDefault(previous)
	transaction := f.manualTransaction(f.purchase)
	f.checkout(t, f.purchase, transaction)
	if got := f.receiveAdverseRead(t, transaction, 1, true); got.Disposition != "held" {
		t.Fatalf("unpaid expiry: %+v", got)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "expired" {
		t.Fatalf("unpaid expiry left the purchase %q", state)
	}
	var reason string
	if err := f.db.QueryRowContext(f.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE financial_scope=$1 AND aggregate_id=$2`,
		payment.NativeFinancialScope(f.scope), transaction).Scan(&reason); err != nil || reason != "adverse_unfunded" {
		t.Fatalf("unpaid expiry receipt reason %q %v", reason, err)
	}
	if got := f.count(t, `SELECT count(*) FROM payment_audit_logs a JOIN gettok_native_purchases p ON a.order_id=p.order_id::text
WHERE p.user_id=$1 AND a.action='NATIVE_PURCHASE_EXPIRED_UNPAID' AND a.operator='system'`); got != 1 {
		t.Fatalf("unpaid expiry audit rows: %d", got)
	}
	if !strings.Contains(audit.String(), "expired without payment") {
		t.Fatalf("unpaid expiry left no audit line: %s", audit.String())
	}
	again, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-again", f.scope, f.purchase.Catalog)
	if err != nil || again.State != "pending" {
		t.Fatalf("payer cannot buy again after an unpaid expiry: %+v %v", again, err)
	}

	// A late deposit to the old address: funded adverse evidence, then even a clean completion.
	// Neither changes the expired purchase, so the warning is the operator's only signal.
	audit.Reset()
	if got := f.receiveAdverseRead(t, transaction, 2, false); got.Disposition != "held" {
		t.Fatalf("late funded evidence: %+v", got)
	}
	if !strings.Contains(audit.String(), "possibly collected funds") || !strings.Contains(audit.String(), f.purchase.ID) {
		t.Fatalf("late deposit left no operator signal: %s", audit.String())
	}
	f.receiveHeld(t, f.checkoutCompletion(t, f.purchase, 0, 3), "adverse_evidence")
	if state := f.purchaseState(t, f.purchase.ID); state != "expired" {
		t.Fatalf("late deposit moved the released purchase to %q", state)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 0 {
		t.Fatalf("late deposit granted %d periods", got)
	}
}

// TestNativePaymentsManualExpiryHoldsAnyFundedReceipt keeps an unfunded expiry from releasing a
// one-time purchase whose payment was already seen with funds, whatever that receipt was held for:
// here a paid fact that does not match the checkout's intent. The expiry holds the purchase for an
// operator instead. A held read that carries no funds does not stop the release.
func TestNativePaymentsManualExpiryHoldsAnyFundedReceipt(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	transaction := f.manualTransaction(f.purchase)
	f.checkout(t, f.purchase, transaction)
	f.receiveHeld(t, f.manualCompletion(t, 0, 1), "paid_profile_mismatch")
	if state := f.purchaseState(t, f.purchase.ID); state != "pending" {
		t.Fatalf("mismatched paid fact moved the purchase to %q", state)
	}
	if got := f.receiveAdverseRead(t, transaction, 2, true); got.Disposition != "held" {
		t.Fatalf("expiry after a paid fact: %+v", got)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "held" {
		t.Fatalf("an expiry after a paid fact left the purchase %q", state)
	}
	if got := f.count(t, `SELECT count(*) FROM payment_audit_logs a JOIN gettok_native_purchases p ON a.order_id=p.order_id::text
WHERE p.user_id=$1 AND a.action='NATIVE_PURCHASE_EXPIRED_UNPAID'`); got != 0 {
		t.Fatalf("an expiry after a paid fact was audited as unpaid: %d", got)
	}
	if _, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-retry", f.scope, f.purchase.Catalog); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("an expiry after a paid fact released the payer slot: %v", err)
	}

	unfunded := newNativeFinancialProfileFixture(t, "one_time")
	other := unfunded.manualTransaction(unfunded.purchase)
	unfunded.checkout(t, unfunded.purchase, other)
	if got := unfunded.receiveRead(t, other, 1, []string{"unsupported"}); got.Disposition != "held" {
		t.Fatalf("read without funds: %+v", got)
	}
	if got := unfunded.receiveAdverseRead(t, other, 2, true); got.Disposition != "held" {
		t.Fatalf("expiry after a read without funds: %+v", got)
	}
	if state := unfunded.purchaseState(t, unfunded.purchase.ID); state != "expired" {
		t.Fatalf("a held read without funds kept the purchase %q", state)
	}
}

// TestNativePaymentsManualExpiryBeforeCheckoutSettlesPurchase covers a quote that expired before the
// checkout named its transaction, for example when the start response was lost and the payer recovered
// the purchase later. The keyless expiry finds no purchase and is only held, so saving the checkout must
// settle it: released when nothing was received, held when funds arrived. Otherwise the purchase would
// stay pending, keep showing the expired quote's address and stay in the refresh queue.
func TestNativePaymentsManualExpiryBeforeCheckoutSettlesPurchase(t *testing.T) {
	for _, tc := range []struct {
		name     string
		unfunded []bool // one keyless adverse read per revision, true for an expiry with nothing received
		want     string
	}{
		{"unpaid expiry releases", []bool{true}, "expired"},
		{"short payment holds", []bool{false}, "held"},
		{"short payment then expiry holds", []bool{false, true}, "held"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNativeFinancialProfileFixture(t, "one_time")
			transaction := f.manualTransaction(f.purchase)
			before := f.purchaseState(t, f.purchase.ID)
			for index, unfunded := range tc.unfunded {
				if got := f.receiveAdverseRead(t, transaction, int64(index+1), unfunded); got.Disposition != "held" || got.UserID != 0 {
					t.Fatalf("adverse read %d before checkout: %+v", index+1, got)
				}
			}
			if state := f.purchaseState(t, f.purchase.ID); state != before {
				t.Fatalf("keyless evidence without a checkout moved the purchase to %q", state)
			}
			f.checkout(t, f.purchase, transaction)
			if state := f.purchaseState(t, f.purchase.ID); state != tc.want {
				t.Fatalf("checkout after the adverse read left the purchase %q, want %q", state, tc.want)
			}
			pending, err := f.store.PendingCollection(f.ctx, "", 100)
			if err != nil {
				t.Fatal(err)
			}
			for _, purchase := range pending {
				if purchase.ID == f.purchase.ID {
					t.Fatal("settled purchase stayed in the refresh queue")
				}
			}
			released := f.count(t, `SELECT count(*) FROM payment_audit_logs a JOIN gettok_native_purchases p ON a.order_id=p.order_id::text
WHERE p.user_id=$1 AND a.action='NATIVE_PURCHASE_EXPIRED_UNPAID'`)
			if (released == 1) != (tc.want == "expired") || released > 1 {
				t.Fatalf("unpaid release audit rows: %d", released)
			}
			// Saving the same checkout again is idempotent and changes nothing.
			f.checkout(t, f.purchase, transaction)
			if state := f.purchaseState(t, f.purchase.ID); state != tc.want {
				t.Fatalf("repeated checkout moved the purchase to %q", state)
			}
			_, err = f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-again", f.scope, f.purchase.Catalog)
			if tc.want == "expired" && err != nil {
				t.Fatalf("payer cannot buy again after an unpaid expiry: %v", err)
			}
			if tc.want == "held" && !errors.Is(err, payment.ErrNativePurchaseExists) {
				t.Fatalf("a short payment released the payer slot: %v", err)
			}
		})
	}
}

// TestNativePaymentsConflictKeepsReleasedPurchaseReleased sends a conflicting copy of the expiry that
// released a purchase after the payer started a new one. The conflict is retained and refused, but the
// released purchase is not revived: holding it next to the live purchase would break the one-live-purchase
// index, roll the whole delivery back and leave the SDK retrying it forever.
func TestNativePaymentsConflictKeepsReleasedPurchaseReleased(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	transaction := f.manualTransaction(f.purchase)
	f.checkout(t, f.purchase, transaction)
	unfunded := []string{"unfunded_terminal", "unsupported", "pending_adverse"}
	if got, err := f.deliverRead(t, transaction, 1, unfunded, f.purchase.RequestKey); err != nil || got.Disposition != "held" {
		t.Fatalf("keyed unpaid expiry: %+v %v", got, err)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "expired" {
		t.Fatalf("unpaid expiry left the purchase %q", state)
	}
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-next", f.scope, f.purchase.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.deliverRead(t, transaction, 1, []string{"unsupported", "pending_adverse"}, f.purchase.RequestKey); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
		t.Fatalf("conflicting copy of the expiry: %v", err)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "expired" {
		t.Fatalf("a conflict revived the released purchase as %q", state)
	}
	if state := f.purchaseState(t, next.ID); state != "pending" {
		t.Fatalf("a conflict moved the payer's new purchase to %q", state)
	}
	if got := f.count(t, `SELECT count(*) FROM gettok_native_payment_conflicts c JOIN gettok_native_purchases p ON c.purchase_key=p.request_key WHERE p.user_id=$1`); got != 1 {
		t.Fatalf("retained conflicts: %d", got)
	}
}

// TestNativePaymentsCanceledSubscriptionHold holds a canceled subscription that later gets adverse
// evidence, through the adverse path and through a conflicting lifecycle body. Without a newer live
// purchase it moves to held, which stops every grant of it. When the payer already bought again, held would
// break the one-live-purchase index and roll the delivery back, so the purchase stays canceled, its grants
// are restricted instead and an operator warning names it. A renewal fact of that purchase that arrives
// afterwards is applied, but its grant is restricted as well and cannot fund usage.
func TestNativePaymentsCanceledSubscriptionHold(t *testing.T) {
	for _, tc := range []struct {
		name     string
		conflict bool
		rebought bool
		want     string
	}{
		{"adverse evidence holds the purchase", false, false, "held"},
		{"conflict holds the purchase", true, false, "held"},
		{"adverse evidence after buying again restricts grants", false, true, "canceled"},
		{"conflict after buying again restricts grants", true, true, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNativeFinancialFixture(t)
			var audit bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
			defer slog.SetDefault(previous)
			if got := f.receive(t, f.complete(t, 0, 1)); got.Disposition != "applied" {
				t.Fatalf("initial paid fact: %+v", got)
			}
			f.receive(t, f.lifecycle(t, 1, "2026-10-15T00:00:00.123456Z", "canceled", false))
			if state := f.purchaseState(t, f.purchase.ID); state != "canceled" {
				t.Fatalf("cancellation left the purchase %q", state)
			}
			var next *payment.NativePurchase
			if tc.rebought {
				var err error
				// The fixture's paid period already ended, so the payer may buy again.
				if next, err = f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-next", f.scope, f.purchase.Catalog); err != nil {
					t.Fatal(err)
				}
			}
			if tc.conflict {
				other := f.lifecycle(t, 1, "2026-10-16T00:00:00.123456Z", "canceled", false)
				raw, digest := evidenceBytes(t, other)
				if _, err := f.store.Receive(f.ctx, raw, digest, f.purchase.RequestKey); !errors.Is(err, payment.ErrNativeEvidenceHeld) {
					t.Fatalf("conflicting lifecycle body: %v", err)
				}
			} else {
				adverse := f.lifecycle(t, 2, "2026-10-16T00:00:00.123456Z", "canceled", false)
				adverse.Flags = []string{"conflict"}
				if got := f.receive(t, adverse); got.Disposition != "held" {
					t.Fatalf("adverse subscription evidence: %+v", got)
				}
			}
			if state := f.purchaseState(t, f.purchase.ID); state != tc.want {
				t.Fatalf("held canceled purchase is %q, want %q", state, tc.want)
			}
			if !tc.rebought {
				return
			}
			if state := f.purchaseState(t, next.ID); state != "pending" {
				t.Fatalf("a hold moved the payer's new purchase to %q", state)
			}
			if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL AND refund_hold_operation_id IS NULL`); got != 0 {
				t.Fatalf("the hold left %d grants of the canceled purchase unrestricted", got)
			}
			if !strings.Contains(audit.String(), "canceled purchase restricted for operator review") || !strings.Contains(audit.String(), f.purchase.ID) {
				t.Fatalf("restricted grants left no operator line: %s", audit.String())
			}
			// A renewal fact that arrives later for the canceled purchase must not fund usage either.
			if got := f.receive(t, f.complete(t, 2, 1)); got.Disposition != "applied" {
				t.Fatalf("late renewal of the canceled purchase: %+v", got)
			}
			if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL AND refund_hold_operation_id IS NULL`); got != 0 {
				t.Fatalf("a later renewal of the canceled purchase left %d usable grants", got)
			}
		})
	}
}

// TestNativePaymentsManualOtherTransactionNeverGrants holds a keyed paid fact for a transaction other
// than the one the checkout named, such as a repeated deposit reported as its own payment. The purchase
// keeps waiting for its own payment, which still grants exactly one period.
func TestNativePaymentsManualOtherTransactionNeverGrants(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	transaction := f.manualTransaction(f.purchase)
	f.checkout(t, f.purchase, transaction)
	other := f.checkoutCompletion(t, f.purchase, 1, 1)
	if other.Aggregate.ID == transaction {
		t.Fatal("fixture reused the checkout transaction")
	}
	f.receiveHeld(t, other, "checkout_transaction_mismatch")
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 0 {
		t.Fatalf("another transaction granted %d periods", got)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "pending" {
		t.Fatalf("another transaction moved the purchase to %q", state)
	}
	if got := f.receive(t, f.checkoutCompletion(t, f.purchase, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("the checkout's own payment: %+v", got)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 1 {
		t.Fatalf("own payment granted %d periods", got)
	}
}

// TestNativePaymentsManualCollectionReviewIsAudited grants an overpaid collection the
// quote it paid for and leaves a review line, so an operator can settle the surplus.
func TestNativePaymentsManualCollectionReviewIsAudited(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	var audit bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
	defer slog.SetDefault(previous)
	overpaid := f.manualCompletion(t, 0, 1)
	overpaid.Completion.Source.APIProfile = "nowpayments-direct-quoted-overpaid-v1"
	if got := f.receive(t, overpaid); got.Disposition != "applied" {
		t.Fatalf("overpaid collection: %+v", got)
	}
	if !strings.Contains(audit.String(), "collection that needs review") || !strings.Contains(audit.String(), `"review":"overpaid"`) ||
		!strings.Contains(audit.String(), f.purchase.ID) {
		t.Fatalf("overpaid grant left no review line: %s", audit.String())
	}
	// The receipt keeps a durable marker; the runbook query in docs/operations/native_gettok_subscriptions.md.
	var marker string
	if err := f.db.QueryRowContext(f.ctx, `SELECT r.reason FROM gettok_native_payment_receipts r
JOIN gettok_native_paid_cycles c ON c.financial_scope = r.financial_scope AND c.transaction_ref = r.aggregate_id
WHERE r.disposition = 'applied' AND r.reason LIKE 'collection_%' AND c.purchase_id = $1`, f.purchase.ID).Scan(&marker); err != nil || marker != "collection_overpaid" {
		t.Fatalf("overpaid receipt marker %q %v", marker, err)
	}
}

// TestNativePaymentsManualRenewalFactIsTerminal holds a renewal-classified fact on a
// one-time purchase as a profile mismatch. It must not wait as awaiting_initial_cycle,
// which would replay it on every later applied receipt, and it must never grant.
func TestNativePaymentsManualRenewalFactIsTerminal(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	message := f.manualCompletion(t, 0, 1)
	message.Completion.Classification = "renewal"
	if got := f.receive(t, message); got.Disposition != "held" {
		t.Fatalf("renewal fact on a one-time purchase: %+v", got)
	}
	var reason string
	if err := f.db.QueryRowContext(f.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id=$2`,
		f.producer, message.MessageID).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason != "paid_profile_mismatch" {
		t.Fatalf("renewal fact on a one-time purchase was held as %q", reason)
	}
	if f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1`) != 0 {
		t.Fatal("renewal fact on a one-time purchase issued a grant")
	}
}

// TestNativePaymentsManualExpiredUnheldCycleReleasesPayer verifies a second
// paid manual period without replenishing or rebinding the expired grant.
func TestNativePaymentsManualExpiredUnheldCycleReleasesPayer(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	first := f.manualCompletion(t, 0, 1)
	if got := f.receive(t, first); got.Disposition != "applied" {
		t.Fatalf("manual first payment: %+v", got)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=3 WHERE user_id=$1 AND source_order_id=$2`, f.purchase.UserID, f.purchase.OrderID); err != nil {
		t.Fatal(err)
	}
	expireManualCycleForTest(t, f)
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-next-period", f.scope, f.purchase.Catalog)
	if err != nil {
		t.Fatalf("expired unheld manual period did not release payer slot: %v", err)
	}
	if next.State != "pending" || next.ID == f.purchase.ID {
		t.Fatalf("next manual purchase was not independently retained: %+v", next)
	}
	previous, err := f.store.FindRequest(f.ctx, f.purchase.UserID, f.purchase.RequestKey)
	if err != nil || previous.State != "expired" {
		t.Fatalf("old manual purchase was not retired: purchase=%+v err=%v", previous, err)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1`); got != 1 {
		t.Fatalf("unpaid next purchase issued a grant: %d", got)
	}

	intent := "intent-" + next.ID
	if err := f.store.SaveCheckout(f.ctx, *next, payment.NativeCheckout{
		State:    "succeeded",
		IntentID: intent,
		Transfer: &payment.NativeTransfer{Address: "syntheticTRONaddress123456789", Asset: "usdttrc20", Amount: "0.25"},
	}); err != nil {
		t.Fatal(err)
	}
	nextFixture := *f
	nextFixture.purchase = next
	second := nextFixture.manualCompletion(t, 1, 1)
	second.Completion.IntentID = intent
	if got := nextFixture.receive(t, second); got.Disposition != "applied" {
		t.Fatalf("manual second payment: %+v", got)
	}
	if got := nextFixture.receive(t, second); got.Disposition != "applied" {
		t.Fatalf("manual second payment replay: %+v", got)
	}
	if got := f.receive(t, first); got.Disposition != "applied" {
		t.Fatalf("expired payment replay: %+v", got)
	}
	if got := f.receive(t, f.manualCompletion(t, 0, 2)); got.Disposition != "applied" {
		t.Fatalf("expired payment revision: %+v", got)
	}
	if got := f.receive(t, f.manualCompletion(t, 2, 1)); got.Disposition != "held" {
		t.Fatalf("late extra payment on expired purchase: %+v", got)
	}
	if f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1`) != 2 ||
		f.count(t, `SELECT count(*) FROM payment_orders WHERE user_id=$1 AND status='COMPLETED'`) != 2 ||
		f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND expires_at>clock_timestamp()`) != 1 {
		t.Fatal("manual renewal did not preserve exactly two paid grants and one current period")
	}
	var oldEnd, newStart time.Time
	var oldUsage, newUsage, newLimit float64
	var newHeld bool
	if err := f.db.QueryRowContext(f.ctx, `SELECT expires_at,monthly_usage_usd FROM user_subscriptions
WHERE user_id=$1 AND source_order_id=$2`, f.purchase.UserID, f.purchase.OrderID).Scan(&oldEnd, &oldUsage); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT starts_at,monthly_usage_usd,monthly_limit_usd,refund_hold_operation_id IS NOT NULL
FROM user_subscriptions WHERE user_id=$1 AND source_order_id=$2`, f.purchase.UserID, next.OrderID).Scan(&newStart, &newUsage, &newLimit, &newHeld); err != nil {
		t.Fatal(err)
	}
	if oldEnd.After(newStart) || oldUsage != 3 || newUsage != 0 || newLimit != f.purchase.Catalog.AllowanceUSD || newHeld {
		t.Fatalf("manual renewal changed retained usage or current grant: old=%v new=%v used=%v/%v limit=%v held=%v", oldEnd, newStart, oldUsage, newUsage, newLimit, newHeld)
	}
}

// TestNativePaymentsManualTransferPolicy verifies that only an explicitly
// configured sandbox evaluation store retains a provider-issued payable address,
// while the default synthetic store refuses it without writing transfer custody.
func TestNativePaymentsManualTransferPolicy(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	issued := payment.NativeCheckout{
		State:    "succeeded",
		IntentID: "intent-" + f.purchase.ID,
		Transfer: &payment.NativeTransfer{Address: "TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z", Asset: "usdttrc20", Amount: "20.000000"},
	}
	if err := f.store.SaveCheckout(f.ctx, *f.purchase, issued); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("synthetic store retained a payable address: %v", err)
	}
	if got := f.count(t, `SELECT count(*) FROM gettok_native_purchases WHERE user_id=$1 AND checkout_transfer IS NOT NULL`); got != 0 {
		t.Fatalf("refused transfer was persisted: %d", got)
	}
	production := f.scope
	production.Environment = "production"
	production.Provider = "paddle"
	if _, err := NewNativeStore(f.db, production, f.producer, WithTransferPolicy(payment.NativeTransferSandboxTron)); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("sandbox transfer policy admitted for production custody: %v", err)
	}
	sandbox, err := NewNativeStore(f.db, f.scope, f.producer, WithTransferPolicy(payment.NativeTransferSandboxTron))
	if err != nil {
		t.Fatal(err)
	}
	if err := sandbox.SaveCheckout(f.ctx, *f.purchase, issued); err != nil {
		t.Fatalf("sandbox evaluation refused a valid provider address: %v", err)
	}
	saved, err := sandbox.FindRequest(f.ctx, f.purchase.UserID, f.purchase.RequestKey)
	if err != nil || saved.CheckoutTransfer == nil || *saved.CheckoutTransfer != *issued.Transfer || saved.State != "pending" {
		t.Fatalf("sandbox transfer not retained exactly: purchase=%+v err=%v", saved, err)
	}
	typo := issued
	typo.Transfer = &payment.NativeTransfer{Address: "TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD61", Asset: "usdttrc20", Amount: "20.000000"}
	if err := sandbox.SaveCheckout(f.ctx, *f.purchase, typo); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("checksum-invalid address replaced or joined retained custody: %v", err)
	}
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1`); got != 0 {
		t.Fatalf("checkout instruction issued a grant: %d", got)
	}
}

// TestNativePaymentsProductionManualProfile runs the NOWPayments production profile through
// PostgreSQL custody. Its store retains a provider-issued TRON destination and grants one period
// for a real collection, while a sandbox-simulated receipt stays held and no other transfer policy,
// simulated collection or neighboring scope can claim the production policy.
func TestNativePaymentsProductionManualProfile(t *testing.T) {
	f := newNativeFinancialScopeFixture(t, "one_time", "production")
	sandbox := f.scope
	sandbox.Environment = "sandbox"
	paddle := f.scope
	paddle.Provider = "paddle"
	for name, build := range map[string]func() (*NativeStore, error){
		"synthetic transfers": func() (*NativeStore, error) {
			return NewNativeStore(f.db, f.scope, f.producer)
		},
		"sandbox transfers": func() (*NativeStore, error) {
			return NewNativeStore(f.db, f.scope, f.producer, WithTransferPolicy(payment.NativeTransferSandboxTron))
		},
		"simulated collection": func() (*NativeStore, error) {
			return NewNativeStore(f.db, f.scope, f.producer, WithTransferPolicy(payment.NativeTransferProductionTron), WithSimulatedSandboxCollection())
		},
		"production policy in sandbox": func() (*NativeStore, error) {
			return NewNativeStore(f.db, sandbox, f.producer, WithTransferPolicy(payment.NativeTransferProductionTron))
		},
		"production policy for paddle": func() (*NativeStore, error) {
			return NewNativeStore(f.db, paddle, f.producer, WithTransferPolicy(payment.NativeTransferProductionTron))
		},
	} {
		if _, err := build(); !errors.Is(err, payment.ErrNativePurchaseConflict) {
			t.Fatalf("%s admitted: %v", name, err)
		}
	}

	issued := payment.NativeCheckout{
		State:    "succeeded",
		IntentID: "intent-" + strconv.FormatInt(f.purchase.UserID, 10),
		Transfer: &payment.NativeTransfer{Address: "TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z", Asset: "usdttrc20", Amount: "10.000000"},
	}
	if err := f.store.SaveCheckout(f.ctx, *f.purchase, issued); err != nil {
		t.Fatalf("production store refused a provider-issued TRON destination: %v", err)
	}
	saved, err := f.store.FindRequest(f.ctx, f.purchase.UserID, f.purchase.RequestKey)
	if err != nil || saved.CheckoutTransfer == nil || *saved.CheckoutTransfer != *issued.Transfer || saved.State != "pending" {
		t.Fatalf("production transfer not retained exactly: purchase=%+v err=%v", saved, err)
	}

	simulated := f.manualCompletion(t, 0, 1)
	simulated.Completion.Source.APIProfile = "nowpayments-direct-sandbox-simulated-v1"
	if got := f.receive(t, simulated); got.Disposition != "held" {
		t.Fatalf("production granted a sandbox-simulated collection: %+v", got)
	}
	if got := f.receive(t, f.manualCompletion(t, 0, 2)); got.Disposition != "applied" {
		t.Fatalf("production NOWPayments collection was not granted: %+v", got)
	}
	var financial string
	if err := f.db.QueryRowContext(f.ctx, `SELECT financial_scope FROM gettok_native_paid_cycles WHERE purchase_id=$1`, f.purchase.ID).Scan(&financial); err != nil {
		t.Fatal(err)
	}
	grants := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`)
	if financial != payment.NativeFinancialScope(f.scope) || grants != 1 {
		t.Fatalf("production paid cycle scope=%s grants=%d", financial, grants)
	}
}

// Start accepts only the retained one-time NOWPayments quote and returns stable synthetic transfer instructions.
// The fixture records the original request identity so the coordinator cannot replace the native order key.
func (h *nativeManualPaymentHostFixture) Start(_ context.Context, purchase payment.NativePurchase) (payment.NativeCheckout, error) {
	if purchase.Scope.Provider != "nowpayments" || purchase.Scope.Environment != "sandbox" ||
		purchase.Catalog.Offer.Profile != "one_time" || purchase.Catalog.Offer.FixedQuote == nil ||
		purchase.Catalog.Offer.FixedQuote.Amount.MinorUnits != "1000" {
		return payment.NativeCheckout{}, errors.New("manual host received an unqualified purchase")
	}
	if h.requestKey == "" {
		h.requestKey = purchase.RequestKey
	} else if h.requestKey != purchase.RequestKey {
		return payment.NativeCheckout{}, errors.New("manual host received a replacement request key")
	}
	h.calls++
	return payment.NativeCheckout{
		State:    "succeeded",
		IntentID: "intent-" + strconv.FormatInt(purchase.UserID, 10),
		Transfer: &payment.NativeTransfer{Address: "syntheticTRONaddress123456789", Asset: "usdttrc20", Amount: "0.25"},
	}, nil
}

// Refresh records which waiting purchase the recovery asked the host to read again.
func (h *nativeManualPaymentHostFixture) Refresh(_ context.Context, purchase payment.NativePurchase) error {
	h.refreshed = append(h.refreshed, purchase.SDKIntentID)
	return nil
}

// Manage rejects every recurring action because this fixture represents a one-time payment with no provider binding.
// Callers receive an error and must not infer a cancellation or refund.
func (h *nativeManualPaymentHostFixture) Manage(context.Context, payment.NativePurchase, string, string) (payment.NativeCheckout, error) {
	return payment.NativeCheckout{}, errors.New("one-time payment does not support recurring management")
}

// ChangePlan rejects every plan change because a one-time payment has no recurring binding to change.
func (h *nativeManualPaymentHostFixture) ChangePlan(context.Context, payment.NativePurchase, string, string) (payment.NativePlanChange, error) {
	return payment.NativePlanChange{}, errors.New("one-time payment does not support plan changes")
}

// TestNativePaymentsManualPurchaseDispatch persists the one-time quote and transfer, then retries the same request key.
// Only a later authenticated paid receipt creates the native allowance.
func TestNativePaymentsManualPurchaseDispatch(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	host := &nativeManualPaymentHostFixture{}
	service, err := payment.NewNativeRecurring(payment.NativePaymentConnection{Store: f.store, Host: host, Scope: f.scope, Offers: []payment.NativeCatalogOffer{f.purchase.Catalog}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	purchase, err := service.Purchase(f.ctx, f.purchase.UserID, f.purchase.Catalog.Offer.OfferID, "financial-test-order")
	if err != nil {
		t.Fatal(err)
	}
	if purchase.State != "pending" || purchase.SDKIntentID != "intent-"+strconv.FormatInt(f.purchase.UserID, 10) ||
		purchase.CheckoutTransfer == nil || purchase.CheckoutTransfer.Address != "syntheticTRONaddress123456789" ||
		purchase.CheckoutTransfer.Asset != "usdttrc20" || purchase.CheckoutTransfer.Amount != "0.25" {
		t.Fatalf("manual checkout was not retained: %+v", purchase)
	}
	if f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1`) != 0 {
		t.Fatal("checkout instructions created a paid allowance")
	}
	repeated, err := service.Purchase(f.ctx, f.purchase.UserID, f.purchase.Catalog.Offer.OfferID, "financial-test-order")
	if err != nil {
		t.Fatal(err)
	}
	if host.calls != 2 || host.requestKey != purchase.RequestKey || purchase.RequestKey != f.purchase.RequestKey ||
		repeated.SDKIntentID != purchase.SDKIntentID || repeated.CheckoutTransfer == nil ||
		*repeated.CheckoutTransfer != *purchase.CheckoutTransfer {
		t.Fatalf("manual retry changed its original intent: calls=%d first=%+v repeated=%+v", host.calls, purchase, repeated)
	}
	// A lost provider notification is recovered by reading the waiting purchase again, never by granting directly.
	// The scope is shared with other fixtures, so only this purchase's intent is asserted.
	if report, err := service.RefreshPending(f.ctx, 100); err != nil || report.Refreshed < 1 || !slices.Contains(host.refreshed, purchase.SDKIntentID) {
		t.Fatalf("waiting purchase was not read back: report=%+v intents=%v err=%v", report, host.refreshed, err)
	}
	// The cursor continues strictly after the last handled ID, so the same purchase is not listed again in one sweep.
	after, err := f.store.PendingCollection(f.ctx, purchase.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, pending := range after {
		if pending.ID <= purchase.ID {
			t.Fatalf("cursor listed %q at or before %q", pending.ID, purchase.ID)
		}
	}
	if f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1`) != 0 {
		t.Fatal("recovery read created a paid allowance")
	}
	if got := f.receive(t, f.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("manual paid receipt: %+v", got)
	}
	if f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`) != 1 {
		t.Fatal("verified one-time payment did not create exactly one native paid cycle")
	}
	host.refreshed = nil
	if _, err := service.RefreshPending(f.ctx, 100); err != nil || slices.Contains(host.refreshed, purchase.SDKIntentID) {
		t.Fatalf("paid purchase was read again: intents=%v err=%v", host.refreshed, err)
	}
}

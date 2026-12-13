package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_recurring.go persists the native payer's immutable recurring purchase
// and its existing payment order before any external dispatch. The payer row
// serializes new checkout admission across server processes; the request key
// recovers the same saved commercial terms after a lost response or catalog edit.
// A still-paid canceled cycle prevents a new overlapping first collection.
//
// Provider operations belong to the Payments SDK host. This store records its
// original intent, binding and uncertainty without implementing mutation retries.
// Checkout responses cannot replace paid evidence or downgrade a receipt already
// committed by the callback. Management request keys retain separate user intents
// while cancellation leaves existing grants and accepted usage unchanged.

const (
	// manualCycleElapsed defines when the already funded manual period can release its payer slot.
	// No uncertain or held purchase is retired by a clock alone.
	manualCycleElapsed = `p.state='active' AND p.offer->>'profile'='one_time'
AND EXISTS(SELECT 1 FROM gettok_native_paid_cycles c JOIN user_subscriptions g ON g.id=c.grant_id
WHERE c.purchase_id=p.id AND c.provider_subscription_ref IS NULL AND c.ends_at<=clock_timestamp()
AND g.native_paid_cycle_id=c.id AND g.expires_at=c.ends_at AND g.refund_hold_operation_id IS NULL)
AND NOT EXISTS(SELECT 1 FROM gettok_native_payment_receipts r
WHERE r.financial_scope=p.financial_scope AND r.purchase_key=p.request_key AND r.disposition='held')`

	// manualRenewalOpen holds for a one-time purchase q, its paid period c and grant g when the
	// period may be renewed in advance: the grant keeps its paid end and has no refund hold, no
	// receipt of the purchase or of its paid transaction waits for review, and nothing else
	// occupies the payer. A keyless receipt of the paid transaction held as
	// purchase_correlation_unavailable needs no review once q's own receipt for that transaction is
	// applied: applyEvidence gives that reason only to evidence with neither a paid fact nor an adverse
	// one, such as the provider's read of a payment still waiting for funds. Any other live purchase
	// occupies the payer, including a follower of q or an earlier purchase kept active by a refund
	// hold after its period ended. The one
	// exception is a one-time purchase whose period elapsed, which Prepare retires before
	// admission and the view already reports as expired; its subquery names that purchase p
	// because manualCycleElapsed reads that alias. Any other unexpired native grant occupies the
	// payer too. Prepare and the purchase view share this predicate, so for a one-time offer of
	// q's scope the view never offers a renewal that Prepare would refuse.
	manualRenewalOpen = `q.state='active' AND q.offer->>'profile'='one_time' AND c.provider_subscription_ref IS NULL
AND g.expires_at=c.ends_at AND g.refund_hold_operation_id IS NULL
AND NOT EXISTS(SELECT 1 FROM gettok_native_payment_receipts r WHERE r.financial_scope=q.financial_scope AND r.disposition='held'
AND (r.purchase_key=q.request_key OR (r.aggregate_type='transaction' AND r.aggregate_id=c.transaction_ref))
AND NOT (r.reason='purchase_correlation_unavailable' AND r.purchase_key='' AND r.aggregate_type='transaction'
AND r.aggregate_id=c.transaction_ref AND EXISTS(SELECT 1 FROM gettok_native_payment_receipts a
WHERE a.financial_scope=r.financial_scope AND a.aggregate_type='transaction' AND a.aggregate_id=r.aggregate_id
AND a.purchase_key=q.request_key AND a.disposition='applied')))
AND NOT EXISTS(SELECT 1 FROM gettok_native_purchases p WHERE p.user_id=q.user_id AND p.id<>q.id
AND p.state NOT IN ('canceled','rejected','expired') AND (` + manualCycleElapsed + `) IS NOT TRUE)
AND NOT EXISTS(SELECT 1 FROM user_subscriptions o WHERE o.user_id=q.user_id AND o.native_paid_cycle_id IS NOT NULL
AND o.expires_at>clock_timestamp() AND o.id<>g.id)`

	// manualRenewable selects the payer's running one-time period in one scope that may be renewed
	// in advance now: it ends within the window ($3 seconds). A window of zero selects nothing.
	manualRenewable = `SELECT q.id AS purchase_id,g.id AS grant_id FROM gettok_native_purchases q
JOIN gettok_native_paid_cycles c ON c.purchase_id=q.id JOIN user_subscriptions g ON g.id=c.grant_id AND g.native_paid_cycle_id=c.id
WHERE q.user_id=$1 AND q.financial_scope=$2 AND ` + manualRenewalOpen + `
AND c.starts_at<=clock_timestamp() AND c.ends_at>clock_timestamp() AND c.ends_at<=clock_timestamp()+make_interval(secs=>$3)`

	// nativePurchaseColumns keeps every native purchase read on the same immutable persisted projection.
	nativePurchaseColumns = `p.id,p.user_id,p.order_id,p.plan_id,p.request_key,p.scope,p.offer,p.terms,
p.expected_minor_units,p.allowance_usd,p.daily_limit_usd,p.weekly_limit_usd,
COALESCE(p.sdk_intent_id,''),COALESCE(p.sdk_operation_id,''),COALESCE(p.sdk_binding_id,''),
COALESCE(p.provider_subscription_ref,''),CASE WHEN ` + manualCycleElapsed + ` THEN 'expired' ELSE p.state END,COALESCE(p.checkout_url,''),p.cancellation_effective_at,
p.subscription_revision,p.subscription_version,p.subscription_status,p.checkout_transfer,
(SELECT max(c.ends_at) FROM gettok_native_paid_cycles c WHERE c.purchase_id=p.id),COALESCE(p.checkout_transaction_ref,''),
(SELECT c.ends_at FROM gettok_native_purchases q JOIN gettok_native_paid_cycles c ON c.purchase_id=q.id
JOIN user_subscriptions g ON g.id=c.grant_id AND g.native_paid_cycle_id=c.id
WHERE q.id=p.id AND c.ends_at>clock_timestamp() AND ` + manualRenewalOpen + `),
p.plan_catalog,p.pending_catalog,p.pending_effective_at,COALESCE(p.pending_request_key,'')`
)

// NativeStore owns native purchase, receipt and grant SQL within the existing database.
type NativeStore struct {
	db        *sql.DB                      // Borrowed native database pool.
	scope     payment.NativePaymentScope   // Configured verified financial connection.
	producer  string                       // Configured immutable SDK publisher.
	transfers payment.NativeTransferPolicy // Admitted direct-transfer destinations.
	simulated bool                         // Sandbox-simulated collection may grant.
	// planChanges lets a verified plan_change charge raise the current grant. Off,
	// every plan_change completion stays held, as before plan changes existed.
	planChanges bool
}

// NativeStoreOption adjusts one store before it is exposed to callers.
type NativeStoreOption func(*NativeStore)

// nativeScanner accepts a row from either an owned transaction or the borrowed pool.
type nativeScanner interface {
	// Scan reads the complete selected native purchase into its caller-owned destinations.
	Scan(...any) error
}

// WithTransferPolicy selects which direct-transfer destinations the store retains.
// The default is NativeTransferSynthetic, so only an explicitly configured
// provider sandbox evaluation or the production NOWPayments profile can persist a
// payable destination. NewNativeStore refuses a policy its scope does not admit.
func WithTransferPolicy(policy payment.NativeTransferPolicy) NativeStoreOption {
	return func(s *NativeStore) { s.transfers = policy }
}

// WithSimulatedSandboxCollection lets receipts whose collection the NOWPayments sandbox
// only simulated grant a paid period. It is valid only with the NOWPayments sandbox
// transfer policy; every other store holds such receipts as simulated_collection_disabled.
func WithSimulatedSandboxCollection() NativeStoreOption {
	return func(s *NativeStore) { s.simulated = true }
}

// WithPlanChanges lets the store follow plan changes of monthly purchases: it
// grants verified upgrade charges (plan_change completions), schedules downgrades
// that subscription evidence confirmed, and grants a renewal at the pending plan.
// The composition sets it from the plan change switch alone, not from checkout,
// so a change Paddle already made still settles after new checkout closes.
// Without it such charges and renewals stay held, and lifecycle evidence
// schedules nothing.
func WithPlanChanges() NativeStoreOption {
	return func(s *NativeStore) { s.planChanges = true }
}

// NewNativeStore binds native custody to one configured provider namespace.
// It does not migrate or close the borrowed pool. Migration and process lifetime
// remain with the existing application composition and its migration role.
// The transfer policy must fit the scope (see NativeTransferPolicy.AdmitsScope), so
// production NOWPayments custody exists only with NativeTransferProductionTron, and
// simulated collection stays limited to the NOWPayments sandbox transfer policy.
func NewNativeStore(db *sql.DB, scope payment.NativePaymentScope, producer string, options ...NativeStoreOption) (*NativeStore, error) {
	if db == nil || !payment.ValidNativePaymentScope(scope) || producer == "" {
		return nil, payment.ErrNativePurchaseConflict
	}
	store := &NativeStore{db: db, scope: scope, producer: producer, transfers: payment.NativeTransferSynthetic}
	for _, option := range options {
		option(store)
	}
	if !store.transfers.AdmitsScope(scope) ||
		(store.simulated && (store.transfers != payment.NativeTransferSandboxTron || scope.Environment != "sandbox" || scope.Provider != "nowpayments")) ||
		(store.planChanges && scope.Provider != "paddle") {
		return nil, payment.ErrNativePurchaseConflict
	}
	return store, nil
}

// scanNativePurchase decodes the retained native terms without consulting the mutable current catalog.
func scanNativePurchase(row nativeScanner) (*payment.NativePurchase, error) {
	p := &payment.NativePurchase{}
	var scope, offer, terms, transfer, plan, pending []byte
	var daily, weekly sql.NullFloat64
	var cancellation, paidUntil, renewable, pendingAt sql.NullTime
	err := row.Scan(&p.ID, &p.UserID, &p.OrderID, &p.Catalog.PlanID, &p.RequestKey, &scope, &offer, &terms,
		&p.Catalog.ExpectedMinorUnits, &p.Catalog.AllowanceUSD, &daily, &weekly,
		&p.SDKIntentID, &p.SDKOperationID, &p.SDKBindingID, &p.ProviderSubscriptionRef, &p.State,
		&p.CheckoutURL, &cancellation, &p.SubscriptionRevision, &p.SubscriptionVersion, &p.SubscriptionStatus, &transfer, &paidUntil,
		&p.CheckoutTransactionRef, &renewable, &plan, &pending, &pendingAt, &p.PendingRequestKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, payment.ErrNativePurchaseNotFound
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(scope, &p.Scope) != nil || json.Unmarshal(offer, &p.Catalog.Offer) != nil || json.Unmarshal(terms, &p.Catalog.Terms) != nil {
		return nil, payment.ErrNativePurchaseConflict
	}
	if len(transfer) != 0 && json.Unmarshal(transfer, &p.CheckoutTransfer) != nil {
		return nil, payment.ErrNativePurchaseConflict
	}
	// Plan change snapshots are complete catalog offers; a NULL column leaves its pointer nil.
	if (len(plan) != 0 && json.Unmarshal(plan, &p.PlanCatalog) != nil) || (len(pending) != 0 && json.Unmarshal(pending, &p.PendingCatalog) != nil) {
		return nil, payment.ErrNativePurchaseConflict
	}
	if pendingAt.Valid {
		p.PendingEffectiveAt = &pendingAt.Time
	}
	if paidUntil.Valid {
		p.PaidUntil = &paidUntil.Time
	}
	if renewable.Valid {
		opens := renewable.Time.Add(-payment.NativeManualRenewalWindow)
		p.RenewalOpensAt = &opens
	}
	if daily.Valid {
		p.Catalog.DailyLimitUSD = &daily.Float64
	}
	if weekly.Valid {
		p.Catalog.WeeklyLimitUSD = &weekly.Float64
	}
	if cancellation.Valid {
		p.CancellationEffectiveAt = &cancellation.Time
	}
	return p, nil
}

// nativeIdentity creates an opaque random identifier without exposing payer or provider credentials.
func nativeIdentity(prefix string) (string, error) {
	var entropy [16]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(entropy[:]), nil
}

// Prepare commits a payer-serialized order and immutable quote before checkout can begin.
// An existing request returns its original snapshot. A different live recurring
// purchase or unexpired paid cycle refuses another collection, including after
// a future-cancellation request. The one exception is a one-time offer bought in
// advance: a running one-time period of the same scope that ends within
// NativeManualRenewalWindow does not occupy the payer when manualRenewalOpen
// admits it, the same rule the purchase view reports. The new purchase records
// it as renews_purchase_id, and validateCycle starts the new period where it
// ends. Order and purchase either both commit or both roll back, so the
// callback never needs to reconstruct purchased terms from a current catalog
// or infer an order from only payer and offer identity.
func (s *NativeStore) Prepare(ctx context.Context, userID int64, key string, scope payment.NativePaymentScope, catalog payment.NativeCatalogOffer) (*payment.NativePurchase, error) {
	if scope != s.scope || !payment.ValidNativeOfferScope(scope, catalog) {
		return nil, payment.ErrNativePurchaseConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Every pre-commit return rolls back both native records; external dispatch starts only after the owning transaction succeeds.
	defer func() { _ = tx.Rollback() }()
	var payer int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR UPDATE`, userID).Scan(&payer); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, payment.ErrNativePurchaseNotFound
		}
		return nil, err
	}
	existing, err := scanNativePurchase(tx.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.user_id=$1 AND p.request_key=$2`, userID, key))
	if err == nil {
		if existing.Scope != scope || existing.Catalog.Offer.OfferID != catalog.Offer.OfferID {
			return nil, payment.ErrNativePurchaseConflict
		}
		return existing, tx.Commit()
	}
	if !errors.Is(err, payment.ErrNativePurchaseNotFound) {
		return nil, err
	}
	// Only a completed manual cycle with no reconciliation hold can release its payer slot.
	// The payer lock covers both this retirement and admission of the next purchase.
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases p SET state='expired',updated_at=clock_timestamp()
WHERE p.user_id=$1 AND `+manualCycleElapsed, userID); err != nil {
		return nil, err
	}
	var renewalWindow float64
	if catalog.Offer.Profile == "one_time" {
		renewalWindow = payment.NativeManualRenewalWindow.Seconds()
	}
	var occupied bool
	var renews sql.NullString
	if err := tx.QueryRowContext(ctx, `WITH renewable AS (`+manualRenewable+`)
SELECT EXISTS(SELECT 1 FROM gettok_native_purchases WHERE user_id=$1 AND state NOT IN ('canceled','rejected','expired') AND id NOT IN (SELECT purchase_id FROM renewable))
OR EXISTS(SELECT 1 FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL AND expires_at>clock_timestamp() AND id NOT IN (SELECT grant_id FROM renewable)),
(SELECT max(purchase_id) FROM renewable)`,
		userID, payment.NativeFinancialScope(scope), renewalWindow).Scan(&occupied, &renews); err != nil {
		return nil, err
	}
	if occupied {
		return nil, payment.ErrNativePurchaseExists
	}
	var planID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM subscription_plans WHERE id=$1 AND for_sale=true`, catalog.PlanID).Scan(&planID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, payment.ErrNativePurchaseConflict
		}
		return nil, err
	}
	id, err := nativeIdentity("native_")
	if err != nil {
		return nil, err
	}
	orderID, err := createNativeOrder(ctx, tx, userID, catalog, catalog.ExpectedMinorUnits, id, "PENDING", "", nil)
	if err != nil {
		return nil, err
	}
	scopeJSON, err := json.Marshal(scope)
	if err != nil {
		return nil, err
	}
	offerJSON, err := json.Marshal(catalog.Offer)
	if err != nil {
		return nil, err
	}
	termsJSON, err := json.Marshal(catalog.Terms)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO gettok_native_purchases
(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,daily_limit_usd,weekly_limit_usd,renews_purchase_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`, id, userID, orderID, planID, key,
		payment.NativeFinancialScope(scope), scopeJSON, offerJSON, termsJSON, catalog.ExpectedMinorUnits,
		catalog.AllowanceUSD, catalog.DailyLimitUSD, catalog.WeeklyLimitUSD, renews)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.FindRequest(ctx, userID, key)
}

// createNativeOrder inserts one existing order row for the original or renewed paid cycle,
// or for an upgrade charge. amount is in exact decimal cents, converted by PostgreSQL
// without a floating-point payment amount: the plan price for a cycle and the
// prorated plan prices for an upgrade (charge less credit), neither with tax added
// on top. The native recurring type keeps legacy one-off fulfillment from writing
// this grant; its complete purchased catalog remains in the order snapshot.
func createNativeOrder(ctx context.Context, tx *sql.Tx, userID int64, catalog payment.NativeCatalogOffer, amount, identity, state, transaction string, expiresAt *time.Time) (int64, error) {
	snapshot, err := json.Marshal(catalog)
	if err != nil {
		return 0, err
	}
	method := "paddle_native"
	if catalog.Offer.Profile == "one_time" {
		method = "crypto_native"
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO payment_orders
(user_id,user_email,user_name,amount,pay_amount,payment_type,payment_trade_no,order_type,plan_id,provider_key,status,
expires_at,paid_at,completed_at,plan_snapshot,billing_snapshot,out_trade_no)
SELECT id,email,username,$2::numeric/100,$2::numeric/100,$9,$3,'native_recurring',$4,'payments_sdk',$5::text,
COALESCE($6::timestamptz,clock_timestamp()+interval '24 hours'),
CASE WHEN $5::text='COMPLETED' THEN clock_timestamp() ELSE NULL END,
CASE WHEN $5::text='COMPLETED' THEN clock_timestamp() ELSE NULL END,$7,$7,$8 FROM users WHERE id=$1 RETURNING id`,
		userID, amount, transaction, catalog.PlanID, state, expiresAt, snapshot, identity, method).Scan(&id)
	return id, err
}

// FindRequest returns only the authenticated payer's exact original purchase identity.
func (s *NativeStore) FindRequest(ctx context.Context, userID int64, key string) (*payment.NativePurchase, error) {
	return scanNativePurchase(s.db.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.user_id=$1 AND p.request_key=$2`, userID, key))
}

// Current returns the latest native purchase while preserving pending and expired history. An
// unpaid advance purchase never hides the paid period it renews: Current returns the renewed
// purchase with its latest unpaid follower attached as Renewal, in whatever state, so the payer
// sees a payable request, a review or an expiry, and a new attempt gets a new request key. A paid
// follower is an ordinary latest purchase. A recurring purchase carries its latest change_plan
// request as PlanChange, so the payer can retry an uncertain one with the same key, and
// PlanChangeAwaitingAt for a succeeded change no evidence has confirmed yet.
func (s *NativeStore) Current(ctx context.Context, userID int64) (*payment.NativePurchase, error) {
	current, err := scanNativePurchase(s.db.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.user_id=$1
AND (p.renews_purchase_id IS NULL OR EXISTS(SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id=p.id))
ORDER BY p.created_at DESC,p.id DESC LIMIT 1`, userID))
	if err != nil {
		return nil, err
	}
	if current.Catalog.Offer.Profile != "one_time" {
		current.PlanChange, err = s.latestPlanChange(ctx, current.ID)
		if err != nil {
			return nil, err
		}
		current.PlanChangeAwaitingAt, err = s.planChangeAwaitingAt(ctx, current.ID)
		if err != nil {
			return nil, err
		}
		return current, nil
	}
	renewal, err := scanNativePurchase(s.db.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p
WHERE p.user_id=$1 AND p.renews_purchase_id=$2 AND NOT EXISTS(SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id=p.id)
ORDER BY p.created_at DESC,p.id DESC LIMIT 1`, userID, current.ID))
	if errors.Is(err, payment.ErrNativePurchaseNotFound) {
		return current, nil
	}
	if err != nil {
		return nil, err
	}
	current.Renewal = renewal
	return current, nil
}

// PendingCollection returns this scope's waiting one-time purchases created in the last two days.
// Only purchases with an SDK intent can be read back from the provider. Rows come in ID order
// after afterID, so a caller's cursor reaches every waiting purchase however many stay abandoned.
func (s *NativeStore) PendingCollection(ctx context.Context, afterID string, limit int) ([]payment.NativePurchase, error) {
	if limit <= 0 || limit > 100 {
		return nil, payment.ErrNativePurchaseConflict
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p
WHERE p.financial_scope=$1 AND p.offer->>'profile'='one_time' AND p.state IN ('pending','unknown')
AND p.sdk_intent_id IS NOT NULL AND p.created_at>clock_timestamp()-interval '2 days' AND p.id>$3
ORDER BY p.id LIMIT $2`, payment.NativeFinancialScope(s.scope), limit, afterID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var pending []payment.NativePurchase
	for rows.Next() {
		purchase, err := scanNativePurchase(rows)
		if err != nil {
			return nil, err
		}
		pending = append(pending, *purchase)
	}
	return pending, rows.Err()
}

// FindOrder maps the payer's original or renewal order back to its retained recurring terms.
func (s *NativeStore) FindOrder(ctx context.Context, userID, orderID int64) (*payment.NativePurchase, error) {
	p, err := scanNativePurchase(s.db.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p
WHERE p.user_id=$1 AND (p.order_id=$2 OR EXISTS(SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id=p.id AND c.order_id=$2))`, userID, orderID))
	if err == nil {
		p.OrderID = orderID
	}
	return p, err
}

// SaveCheckout atomically retains one SDK dispatch result without replacing a saved payment identity.
// The update accepts only matching intent, operation, binding, URL, transfer and transaction values, and it changes state only while the purchase is pending or unknown. A paid or held state written by concurrent evidence therefore remains authoritative when the checkout response arrives later. Transfer instructions are stored once as JSONB; repeated dispatch responses cannot replace them.
// A one-time checkout that names its transaction also settles adverse evidence that arrived first, see settleEarlierAdverse.
func (s *NativeStore) SaveCheckout(ctx context.Context, p payment.NativePurchase, value payment.NativeCheckout) error {
	if p.Scope != s.scope {
		return payment.ErrNativePurchaseConflict
	}
	var transfer any
	if value.Transfer != nil {
		// Outside sandbox only the production NOWPayments store, which NewNativeStore binds to
		// NativeTransferProductionTron, may retain a destination the buyer is asked to pay.
		payable := p.Scope.Environment == "sandbox" || s.transfers == payment.NativeTransferProductionTron
		if p.Catalog.Offer.Profile != "one_time" || !payable || !value.Transfer.ValidFor(s.transfers) || value.CheckoutURL != "" {
			return payment.ErrNativePurchaseConflict
		}
		encoded, err := json.Marshal(value.Transfer)
		if err != nil {
			return err
		}
		// Pass JSON text so the explicit JSONB cast decodes an object rather than a driver bytea value.
		transfer = string(encoded)
	}
	if p.Catalog.Offer.Profile == "one_time" && (value.CheckoutURL != "" || (value.State == "succeeded" && value.Transfer == nil)) {
		return payment.ErrNativePurchaseConflict
	}
	state := value.State
	if state == "succeeded" || state == "deferred" {
		state = "pending"
	}
	if state == "outcome_unknown" {
		state = "unknown"
	}
	if state == "unsupported" {
		state = "rejected"
	}
	if state != "pending" && state != "unknown" && state != "rejected" {
		return payment.ErrNativePurchaseConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	settle := p.Catalog.Offer.Profile == "one_time" && value.TransactionRef != ""
	if settle {
		// Receive takes this transaction lock before it looks a purchase up by its checkout transaction, then
		// the payer and purchase rows. Taking the same locks in that order means evidence either commits
		// first and is settled below, or waits and then finds this checkout.
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`,
			nativeAggregateLock(payment.NativeFinancialScope(p.Scope), "transaction", value.TransactionRef)); err != nil {
			return err
		}
		var userID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, p.UserID).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return payment.ErrNativePurchaseConflict
		}
		if err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET
sdk_intent_id=COALESCE(sdk_intent_id,NULLIF($3,'')),sdk_operation_id=COALESCE(sdk_operation_id,NULLIF($4,'')),
sdk_binding_id=COALESCE(sdk_binding_id,NULLIF($5,'')),checkout_url=COALESCE(NULLIF($6,''),checkout_url),
checkout_transfer=COALESCE(checkout_transfer,$8::jsonb),checkout_transaction_ref=COALESCE(checkout_transaction_ref,NULLIF($9,'')),
state=CASE WHEN state IN ('pending','unknown') THEN $7 ELSE state END,updated_at=clock_timestamp()
WHERE id=$1 AND user_id=$2 AND ($3='' OR sdk_intent_id IS NULL OR sdk_intent_id=$3)
AND ($5='' OR sdk_binding_id IS NULL OR sdk_binding_id=$5)
AND ($4='' OR sdk_operation_id IS NULL OR sdk_operation_id=$4)
AND ($8::jsonb IS NULL OR checkout_transfer IS NULL OR checkout_transfer=$8::jsonb)
AND ($9='' OR checkout_transaction_ref IS NULL OR checkout_transaction_ref=$9)`, p.ID, p.UserID, value.IntentID, value.OperationID, value.BindingID, value.CheckoutURL, state, transfer, value.TransactionRef)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return payment.ErrNativePurchaseConflict
	}
	var settled *payment.NativePurchase
	if settle {
		if settled, err = settleEarlierAdverse(ctx, tx, p.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if settled != nil {
		// The same lines receive writes, so the runbook signals and alerts cover a purchase settled here too.
		attributes := []any{"component", "repository.native_payments", "purchase_id", settled.ID, "transaction_ref", settled.CheckoutTransactionRef, "settled_at", "checkout"}
		switch settled.State {
		case "held":
			slog.WarnContext(ctx, "native purchase held for operator review", append(attributes, "profile", settled.Catalog.Offer.Profile)...)
		case "expired":
			slog.WarnContext(ctx, "native one-time purchase expired without payment", attributes...)
		}
	}
	return nil
}

// settleEarlierAdverse applies adverse evidence that reached GetTok before the checkout named its
// transaction, for example when the start response was lost and the quote expired before the payer
// recovered the purchase. That keyless evidence found no purchase, so it was only held. Without this
// step the purchase would stay pending, show the transfer request of an expired quote and stay in the
// refresh queue, where a repeated read of the same expiry is a duplicate that changes nothing.
// It runs under the payer lock, so settleUnpaidOneTime keeps the rules receive uses: released only when
// nothing was collected, otherwise held. A held receipt whose body no longer decodes holds the purchase.
// It returns the purchase with its new state only when that state changed, so the caller logs after commit.
func settleEarlierAdverse(ctx context.Context, tx *sql.Tx, id string) (*payment.NativePurchase, error) {
	p, err := scanNativePurchase(tx.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.id=$1 FOR UPDATE`, id))
	if err != nil {
		return nil, err
	}
	if p.State != "pending" && p.State != "unknown" {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT producer_namespace,body_digest,body FROM gettok_native_payment_receipts
WHERE financial_scope=$1 AND aggregate_type='transaction' AND aggregate_id=$2 AND disposition='held'
AND reason IN ('adverse_evidence','adverse_unfunded') ORDER BY revision,message_id`, payment.NativeFinancialScope(p.Scope), p.CheckoutTransactionRef)
	if err != nil {
		return nil, err
	}
	var retained []*payment.NativeEvidenceEnvelope
	undecodable := false
	for rows.Next() {
		var producer, digest string
		var body []byte
		if err := rows.Scan(&producer, &digest, &body); err != nil {
			_ = rows.Close()
			return nil, err
		}
		message, err := payment.DecodeNativeEvidence(body, digest, p.Scope, producer)
		if err != nil {
			undecodable = true
			continue
		}
		retained = append(retained, message)
	}
	// The driver runs one statement at a time on a transaction, so the rows are closed before the updates below.
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if undecodable {
		if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET state='held',updated_at=clock_timestamp() WHERE id=$1`, p.ID); err != nil {
			return nil, err
		}
	} else {
		for _, message := range retained {
			if !nativeAdverse(message) {
				continue
			}
			if err := settleUnpaidOneTime(ctx, tx, p, message); err != nil {
				return nil, err
			}
		}
	}
	var settled string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM gettok_native_purchases WHERE id=$1`, p.ID).Scan(&settled); err != nil {
		return nil, err
	}
	if settled == p.State {
		return nil, nil
	}
	p.State = settled
	return p, nil
}

// SaveManagement retains one user-requested action before the SDK can dispatch it.
// A repeated client request key must identify the same action. A later deliberate
// action can use a new key, including renewal of an expired payment-update link.
func (s *NativeStore) SaveManagement(ctx context.Context, p payment.NativePurchase, action, requestKey string) (string, error) {
	// Like Prepare and SaveCheckout, management writes stay inside this store's financial scope.
	if p.Scope != s.scope {
		return "", payment.ErrNativePurchaseConflict
	}
	key := payment.NativeManagementKey(p.UserID, requestKey)
	var existing string
	err := s.db.QueryRowContext(ctx, `INSERT INTO gettok_native_management_requests(purchase_id,request_key,kind)
VALUES($1,$2,$3) ON CONFLICT(purchase_id,request_key) DO UPDATE SET request_key=EXCLUDED.request_key RETURNING kind`, p.ID, key, action).Scan(&existing)
	if err != nil {
		return "", err
	}
	if existing != action {
		return "", payment.ErrNativePurchaseConflict
	}
	return key, nil
}

// SaveManagementResult commits the retained action result and an observed cancellation schedule.
// It changes no allowance, paid boundary or usage counter. Pending and unknown
// results leave the action available for recovery through its original SDK key.
func (s *NativeStore) SaveManagementResult(ctx context.Context, p payment.NativePurchase, action, key string, value payment.NativeCheckout) error {
	if p.Scope != s.scope {
		return payment.ErrNativePurchaseConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Preserve management custody and purchase schedule together, rolling back both if either ordered update cannot complete.
	defer func() { _ = tx.Rollback() }()
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE gettok_native_management_requests SET state=$4,result=$5,updated_at=clock_timestamp()
WHERE purchase_id=$1 AND request_key=$2 AND kind=$3`, p.ID, key, action, value.State, data)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return fmt.Errorf("native management custody: %w", payment.ErrNativePurchaseConflict)
	}
	if action == "cancel" && value.State == "succeeded" && value.EffectiveAt != nil {
		_, err = tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET cancellation_effective_at=$3,
state=CASE WHEN state IN ('active','past_due','cancel_scheduled') THEN 'cancel_scheduled' ELSE state END,
updated_at=clock_timestamp() WHERE id=$1 AND user_id=$2`, p.ID, p.UserID, value.EffectiveAt)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

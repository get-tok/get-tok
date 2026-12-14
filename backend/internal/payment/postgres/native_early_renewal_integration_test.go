//go:build integration

package postgres

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	dbent "github.com/TokenFlux/TokenRouter/ent"
	_ "github.com/TokenFlux/TokenRouter/ent/runtime"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
)

// native_early_renewal_integration_test.go runs an early renewal on paid
// periods around the current time, so the periodic expiry job and the billing
// admission path see the same clock as production.

// TestNativePaymentsEarlyRenewalRefundReopensPredecessor refunds an early
// renewal after the expiry job already marked the shortened grant expired. The
// predecessor must get back both its paid end and a usable status: the funding
// handoff moves the payer's key back to it and new work is admitted on it.
func TestNativePaymentsEarlyRenewalRefundReopensPredecessor(t *testing.T) {
	f := newNativeFinancialFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	start, renewed := now.Add(-10*24*time.Hour), now.Add(-time.Hour)
	period := func(from time.Time) *payment.NativePaidInterval {
		return &payment.NativePaidInterval{StartsAt: from.Format(time.RFC3339Nano), EndsAt: from.AddDate(0, 1, 0).Format(time.RFC3339Nano)}
	}
	initial := f.complete(t, 0, 1)
	initial.Completion.Lines[0].Period = period(start)
	if receipt := f.receive(t, initial); receipt.Disposition != "applied" {
		t.Fatalf("initial disposition %q", receipt.Disposition)
	}
	renewal := f.complete(t, 1, 1)
	renewal.Completion.Lines[0].Period = period(renewed)
	if receipt := f.receive(t, renewal); receipt.Disposition != "applied" {
		t.Fatalf("early renewal disposition %q", receipt.Disposition)
	}
	var predecessor, successor int64
	var status string
	if err := f.db.QueryRowContext(f.ctx, `SELECT id,status FROM user_subscriptions WHERE user_id=$1 AND starts_at=$2`, f.purchase.UserID, start).Scan(&predecessor, &status); err != nil {
		t.Fatal(err)
	}
	if status != billing.SubscriptionStatusExpired {
		t.Fatalf("grant ended in the past by an early renewal kept status %q", status)
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT id FROM user_subscriptions WHERE user_id=$1 AND starts_at=$2`, f.purchase.UserID, renewed).Scan(&successor); err != nil {
		t.Fatal(err)
	}
	// The periodic expiry job runs between the renewal and its refund.
	subscriptions := billingpostgres.NewUserSubscriptionRepository(dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, f.db))))
	if _, err := subscriptions.BatchUpdateExpiredStatus(f.ctx); err != nil {
		t.Fatal(err)
	}
	// Desktop already moved its key to the renewal grant before the refund.
	group := f.purchase.Catalog.Terms.GroupIDs[0]
	identity := "native-early-" + strconv.FormatInt(f.purchase.UserID, 10)
	secret, epoch := "sk-gtkn-"+identity, "synthetic-authority-epoch-0000000001"
	var key int64
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO api_keys(user_id,key,name,group_id,billing_mode,preferred_subscription_id,managed_by) VALUES($1,$2,$3,$4,'subscription',$5,'gtkn:abcdefghijklmnopqrstuvwxyza') RETURNING id`, f.purchase.UserID, secret, identity, group, successor).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `INSERT INTO gettok_native_grants(id,user_id,installation_id,client_id,resource,authority_epoch,security_version,expires_at) VALUES($1,$2,$1,'agent-teams-desktop','http://127.0.0.1:19000',$3,1,NOW()+interval '30 days')`, identity, f.purchase.UserID, epoch); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `INSERT INTO gettok_native_recipients(grant_id,binding_id,operation_id,payload_hash,user_id,key_id,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,state) VALUES($1,'recipient','operation','digest',$2,$3,$4,$5,$6,'gpt-5.1','opencode','http://127.0.0.1:19000/v1','active')`, identity, f.purchase.UserID, key, secret, successor, group); err != nil {
		t.Fatal(err)
	}
	refund := f.complete(t, 1, 2)
	refund.Completion.Lines[0].Period = period(renewed)
	refund.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
	if receipt := f.receive(t, refund); receipt.Disposition != "held" {
		t.Fatalf("refund disposition %q", receipt.Disposition)
	}
	var end time.Time
	if err := f.db.QueryRowContext(f.ctx, `SELECT expires_at,status FROM user_subscriptions WHERE id=$1`, predecessor).Scan(&end, &status); err != nil {
		t.Fatal(err)
	}
	if !end.Equal(start.AddDate(0, 1, 0)) || status != billing.SubscriptionStatusActive {
		t.Fatalf("refunded early renewal left the predecessor at %s with status %q", end, status)
	}
	settlement := billingpostgres.NewSettlementStore(f.db, timezone.NewCalendar(time.UTC), nil)
	prepared, err := settlement.PrepareNativeGrant(f.ctx, f.purchase.UserID, key, group, epoch, secret)
	if err != nil {
		t.Fatalf("funding handoff after the refund: %v", err)
	}
	if prepared.ID != predecessor {
		t.Fatalf("funding handoff chose grant %d, want the restored grant %d", prepared.ID, predecessor)
	}
	admitted, err := settlement.AdmitNativeUsage(f.ctx, billing.NativeAdmissionRequest{
		UserID: f.purchase.UserID, KeyID: key, KeyCredential: secret, GrantID: predecessor, GroupID: group,
		Model: "gpt-5.1", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: epoch,
		CurrentAccountVersion: func(string, string) int64 { return 1 },
	})
	if err != nil {
		t.Fatalf("admission on the restored grant: %v", err)
	}
	if admitted.GrantID != predecessor {
		t.Fatalf("admission used grant %d, want the restored grant %d", admitted.GrantID, predecessor)
	}
}

// TestNativePaymentsEarlyRenewalRefundKeepsElapsedPredecessorExpired refunds an
// early renewal after the predecessor's own paid period has also ended. The
// predecessor gets its paid end back, but that end is in the past, so the grant
// must stay expired instead of becoming usable again.
func TestNativePaymentsEarlyRenewalRefundKeepsElapsedPredecessorExpired(t *testing.T) {
	f := newNativeFinancialFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	start := now.AddDate(0, -1, -10)
	renewed := start.Add(15 * 24 * time.Hour)
	period := func(from time.Time) *payment.NativePaidInterval {
		return &payment.NativePaidInterval{StartsAt: from.Format(time.RFC3339Nano), EndsAt: from.AddDate(0, 1, 0).Format(time.RFC3339Nano)}
	}
	initial := f.complete(t, 0, 1)
	initial.Completion.Lines[0].Period = period(start)
	if receipt := f.receive(t, initial); receipt.Disposition != "applied" {
		t.Fatalf("initial disposition %q", receipt.Disposition)
	}
	renewal := f.complete(t, 1, 1)
	renewal.Completion.Lines[0].Period = period(renewed)
	if receipt := f.receive(t, renewal); receipt.Disposition != "applied" {
		t.Fatalf("early renewal disposition %q", receipt.Disposition)
	}
	subscriptions := billingpostgres.NewUserSubscriptionRepository(dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, f.db))))
	if _, err := subscriptions.BatchUpdateExpiredStatus(f.ctx); err != nil {
		t.Fatal(err)
	}
	refund := f.complete(t, 1, 2)
	refund.Completion.Lines[0].Period = period(renewed)
	refund.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
	if receipt := f.receive(t, refund); receipt.Disposition != "held" {
		t.Fatalf("refund disposition %q", receipt.Disposition)
	}
	var end time.Time
	var status string
	if err := f.db.QueryRowContext(f.ctx, `SELECT expires_at,status FROM user_subscriptions WHERE user_id=$1 AND starts_at=$2`, f.purchase.UserID, start).Scan(&end, &status); err != nil {
		t.Fatal(err)
	}
	if !end.Equal(start.AddDate(0, 1, 0)) || status != billing.SubscriptionStatusExpired {
		t.Fatalf("elapsed predecessor restored to %s with status %q", end, status)
	}
}

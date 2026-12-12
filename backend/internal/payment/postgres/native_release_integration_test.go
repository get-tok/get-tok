//go:build integration

package postgres

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// TestNativePaymentsReleaseHeldOneTime lets an operator release a held one-time purchase after
// settling its short payment. The release is audited with the operator and reason, the payer can
// buy again, a late completion stays held, and nothing paid, recurring or settled can be released.
func TestNativePaymentsReleaseHeldOneTime(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	transaction := f.manualTransaction(f.purchase)
	f.checkout(t, f.purchase, transaction)
	if got := f.receiveAdverseRead(t, transaction, 1, false); got.Disposition != "held" {
		t.Fatalf("short payment: %+v", got)
	}
	for _, invalid := range [][3]string{{f.purchase.ID, "", "refunded"}, {f.purchase.ID, "ops", " "}, {"", "ops", "refunded"}} {
		if _, err := ReleaseNativeOneTime(f.ctx, f.db, invalid[0], invalid[1], invalid[2]); !errors.Is(err, payment.ErrNativePurchaseConflict) {
			t.Fatalf("release accepted %q: %v", invalid, err)
		}
	}
	if _, err := ReleaseNativeOneTime(f.ctx, f.db, "missing-purchase", "ops", "refunded"); !errors.Is(err, payment.ErrNativePurchaseNotFound) {
		t.Fatalf("release of an unknown purchase: %v", err)
	}
	previous, err := ReleaseNativeOneTime(f.ctx, f.db, f.purchase.ID, "ops-anna", "refunded the short payment")
	if err != nil || previous != "held" {
		t.Fatalf("release: %q %v", previous, err)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "expired" {
		t.Fatalf("released purchase state %q", state)
	}
	if got := f.count(t, `SELECT count(*) FROM payment_audit_logs a JOIN gettok_native_purchases p ON a.order_id=p.order_id::text
WHERE p.user_id=$1 AND a.action='NATIVE_PURCHASE_RELEASED' AND a.operator='ops-anna' AND a.detail LIKE '%refunded the short payment%'`); got != 1 {
		t.Fatalf("release audit rows: %d", got)
	}
	if _, err := ReleaseNativeOneTime(f.ctx, f.db, f.purchase.ID, "ops", "again"); !errors.Is(err, payment.ErrNativePurchaseConflict) || !strings.Contains(err.Error(), "already expired") {
		t.Fatalf("second release: %v", err)
	}
	// The short payment's adverse evidence still holds a clean read of the same payment.
	f.receiveHeld(t, f.checkoutCompletion(t, f.purchase, 0, 2), "adverse_evidence")
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-after-release", f.scope, f.purchase.Catalog)
	if err != nil || next.State != "pending" {
		t.Fatalf("payer cannot buy after a release: %+v %v", next, err)
	}

	paid := newNativeFinancialProfileFixture(t, "one_time")
	if got := paid.receive(t, paid.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("paid one-time purchase: %+v", got)
	}
	if _, err := ReleaseNativeOneTime(paid.ctx, paid.db, paid.purchase.ID, "ops", "mistake"); !errors.Is(err, payment.ErrNativePurchaseConflict) || !strings.Contains(err.Error(), "paid period") {
		t.Fatalf("release of a paid purchase: %v", err)
	}
	recurring := newNativeFinancialFixture(t)
	if _, err := ReleaseNativeOneTime(recurring.ctx, recurring.db, recurring.purchase.ID, "ops", "mistake"); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("release of a recurring purchase: %v", err)
	}

	// The audit log keeps one release per order: a purchase that is somehow live again after a
	// release is refused with a clear error and stays as it was.
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET state='expired' WHERE id=$1`, next.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET state='held' WHERE id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ReleaseNativeOneTime(f.ctx, f.db, f.purchase.ID, "ops", "again"); !errors.Is(err, payment.ErrNativePurchaseConflict) || !strings.Contains(err.Error(), "already released") {
		t.Fatalf("repeat release after a re-hold: %v", err)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "held" {
		t.Fatalf("refused repeat release changed the purchase to %q", state)
	}
}

// TestNativePaymentsReleasePendingOneTimeHoldsLateDeposit releases a checked-out purchase that never
// heard from the provider. No adverse evidence exists for its payment, so only the late one-time
// guard stops a deposit that arrives afterwards: it is held, grants nothing and warns the operator.
func TestNativePaymentsReleasePendingOneTimeHoldsLateDeposit(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	var audit bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
	defer slog.SetDefault(previous)
	f.checkout(t, f.purchase, f.manualTransaction(f.purchase))
	if state, err := ReleaseNativeOneTime(f.ctx, f.db, f.purchase.ID, "ops", "buyer abandoned the payment"); err != nil || state != "pending" {
		t.Fatalf("release of a pending purchase: %q %v", state, err)
	}
	audit.Reset()
	f.receiveHeld(t, f.checkoutCompletion(t, f.purchase, 0, 1), "late_one_time_payment")
	if got := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL`); got != 0 {
		t.Fatalf("late deposit after a release granted %d periods", got)
	}
	if state := f.purchaseState(t, f.purchase.ID); state != "expired" {
		t.Fatalf("late deposit moved the released purchase to %q", state)
	}
	if !strings.Contains(audit.String(), "possibly collected funds") || !strings.Contains(audit.String(), "late_one_time_payment") {
		t.Fatalf("late deposit left no operator signal: %s", audit.String())
	}
	// The held receipts query in docs/operations/native_gettok_subscriptions.md lists the deposit.
	var reason, state string
	if err := f.db.QueryRowContext(f.ctx, `SELECT q.reason, q.state FROM (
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
ORDER BY r.created_at DESC) q WHERE q.purchase_id = $1`, f.purchase.ID).Scan(&reason, &state); err != nil || reason != "late_one_time_payment" || state != "expired" {
		t.Fatalf("held receipts query missed the late deposit: %q %q %v", reason, state, err)
	}
	// Evidence for a payment no purchase named is logged as well.
	audit.Reset()
	if got := f.receiveAdverseRead(t, fmt.Sprintf("txn_%026d", f.purchase.UserID*100+99), 1, true); got.Disposition != "held" {
		t.Fatalf("evidence for an unknown payment: %+v", got)
	}
	if !strings.Contains(audit.String(), "without a matching purchase") {
		t.Fatalf("evidence without a purchase left no log: %s", audit.String())
	}
}

// TestNativePaymentsReleaseRequiresSchema accepts the migrated database and refuses one that lacks
// the release migration. A private schema with its own schema_migrations table stands in for an older
// deployment on one pinned connection, so the shared test database is never changed.
func TestNativePaymentsReleaseRequiresSchema(t *testing.T) {
	f := newNativeFinancialProfileFixture(t, "one_time")
	if err := RequireNativeReleaseSchema(f.ctx, f.db); err != nil {
		t.Fatalf("migrated database refused: %v", err)
	}
	older := openNativeTestDatabase(t)
	older.SetMaxOpenConns(1)
	schema := "release_check_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	t.Cleanup(func() {
		if _, err := f.db.ExecContext(f.ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE`); err != nil {
			t.Errorf("drop %s: %v", schema, err)
		}
	})
	for _, statement := range []string{
		`CREATE SCHEMA ` + schema,
		`CREATE TABLE ` + schema + `.schema_migrations(filename TEXT PRIMARY KEY)`,
		`INSERT INTO ` + schema + `.schema_migrations(filename) VALUES('334_gettok_native_early_renewal.sql')`,
		`SET search_path TO ` + schema,
	} {
		if _, err := older.ExecContext(f.ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := RequireNativeReleaseSchema(f.ctx, older); err == nil || !strings.Contains(err.Error(), NativeReleaseMigration) {
		t.Fatalf("database without %s was accepted: %v", NativeReleaseMigration, err)
	}
	if _, err := older.ExecContext(f.ctx, `INSERT INTO schema_migrations(filename) VALUES($1)`, NativeReleaseMigration); err != nil {
		t.Fatal(err)
	}
	if err := RequireNativeReleaseSchema(f.ctx, older); err != nil {
		t.Fatalf("database with %s refused: %v", NativeReleaseMigration, err)
	}
}

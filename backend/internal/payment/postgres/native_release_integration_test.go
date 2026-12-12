//go:build integration

package postgres

import (
	"errors"
	"testing"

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
	if _, err := ReleaseNativeOneTime(f.ctx, f.db, f.purchase.ID, "ops", "again"); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("second release: %v", err)
	}
	if got := f.receive(t, f.manualCompletion(t, 0, 2)); got.Disposition != "held" {
		t.Fatalf("late completion for a released purchase: %+v", got)
	}
	next, err := f.store.Prepare(f.ctx, f.purchase.UserID, f.purchase.RequestKey+"-after-release", f.scope, f.purchase.Catalog)
	if err != nil || next.State != "pending" {
		t.Fatalf("payer cannot buy after a release: %+v %v", next, err)
	}

	paid := newNativeFinancialProfileFixture(t, "one_time")
	if got := paid.receive(t, paid.manualCompletion(t, 0, 1)); got.Disposition != "applied" {
		t.Fatalf("paid one-time purchase: %+v", got)
	}
	if _, err := ReleaseNativeOneTime(paid.ctx, paid.db, paid.purchase.ID, "ops", "mistake"); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("release of a paid purchase: %v", err)
	}
	recurring := newNativeFinancialFixture(t)
	if _, err := ReleaseNativeOneTime(recurring.ctx, recurring.db, recurring.purchase.ID, "ops", "mistake"); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("release of a recurring purchase: %v", err)
	}
}

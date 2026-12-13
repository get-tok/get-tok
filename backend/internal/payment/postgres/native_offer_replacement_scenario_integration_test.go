//go:build integration

package postgres

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_offer_replacement_scenario_integration_test.go follows the runbook procedure for
// a new offer revision: version 2 replaces version 1 under the same offer ID in
// the native catalog. Purchases made on version 1 keep their saved snapshot for
// dispatch recovery, paid evidence, renewals, the current view and cancellation;
// only a new purchase receives version 2.

// nativeReplacementHostFixture records the offer revision each dispatch carries.
type nativeReplacementHostFixture struct {
	fail     int                // Remaining Start calls answered with a lost response.
	started  map[int64][]string // Offer versions sent per payer.
	managed  []string           // Offer versions sent with management actions.
	effectAt time.Time          // Cancellation effective time returned by Manage.
}

// Start returns the payer's stable synthetic intent and binding, after first
// losing the configured number of responses as a transport failure.
func (h *nativeReplacementHostFixture) Start(_ context.Context, purchase payment.NativePurchase) (payment.NativeCheckout, error) {
	h.started[purchase.UserID] = append(h.started[purchase.UserID], purchase.Catalog.Offer.Version)
	if h.fail > 0 {
		h.fail--
		return payment.NativeCheckout{}, errors.New("synthetic lost response")
	}
	user := strconv.FormatInt(purchase.UserID, 10)
	return payment.NativeCheckout{State: "succeeded", IntentID: "intent-" + user, BindingID: "binding-" + user}, nil
}

// Manage records the purchased revision and schedules a period-end cancellation.
func (h *nativeReplacementHostFixture) Manage(_ context.Context, purchase payment.NativePurchase, action, _ string) (payment.NativeCheckout, error) {
	h.managed = append(h.managed, action+":"+purchase.Catalog.Offer.Version)
	return payment.NativeCheckout{State: "succeeded", EffectiveAt: &h.effectAt}, nil
}

// Refresh is never needed here: only the one-time scope recovers lost notifications by provider reads.
func (h *nativeReplacementHostFixture) Refresh(context.Context, payment.NativePurchase) error {
	return errors.New("unexpected provider refresh in the recurring offer replacement scenario")
}

// ChangePlan is never needed here: the offer replacement scenario keeps plan changes closed.
func (h *nativeReplacementHostFixture) ChangePlan(context.Context, payment.NativePurchase, string, string) (payment.NativePlanChange, error) {
	return payment.NativePlanChange{}, errors.New("unexpected plan change in the recurring offer replacement scenario")
}

// TestNativePaymentsOfferReplacementKeepsSavedTerms switches the catalog to
// version 2 after a version 1 purchase was prepared and its first response was
// lost. Recovery, paid evidence and management keep version 1; another payer
// buys version 2, and the version 1 payer cannot buy again while paid.
func TestNativePaymentsOfferReplacementKeepsSavedTerms(t *testing.T) {
	f := newNativeFinancialFixture(t)
	v1 := f.purchase.Catalog
	v2 := v1
	v2.Offer.Version, v2.Terms.OfferVersion = "2", "2"
	v2.Offer.Lines = append([]payment.NativeOfferLine(nil), v1.Offer.Lines...)
	v2.Terms.GroupIDs = append([]int64(nil), v1.Terms.GroupIDs...)
	v2.Terms.Models = append([]string(nil), v1.Terms.Models...)
	v2.Terms.MaxInputBytes, v2.Terms.MaxOutputTokens, v2.Terms.MaxAccepted = 2*v1.Terms.MaxInputBytes, 2*v1.Terms.MaxOutputTokens, 4

	// Both revisions under one offer ID are refused; the runbook replaces instead.
	if _, err := payment.NewNativeRecurring(payment.NativePaymentConnection{Store: f.store, Scope: f.scope, Offers: []payment.NativeCatalogOffer{v1, v2}}); !errors.Is(err, payment.ErrNativePurchaseConflict) {
		t.Fatalf("catalog accepted two revisions of one offer ID: %v", err)
	}
	host := &nativeReplacementHostFixture{fail: 1, started: map[int64][]string{}, effectAt: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)}
	service, err := payment.NewNativeRecurring(payment.NativePaymentConnection{Store: f.store, Host: host, Scope: f.scope, Offers: []payment.NativeCatalogOffer{v2}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	offers, enabled := service.Offers()
	if !enabled || len(offers) != 1 || offers[0].Offer.Version != "2" {
		t.Fatalf("catalog does not offer only version 2: %+v", offers)
	}

	// A lost response leaves the order unknown; the retry repeats the version 1 snapshot.
	if _, err := service.Purchase(f.ctx, f.purchase.UserID, v1.Offer.OfferID, "financial-test-order"); err != nil {
		t.Fatal(err)
	}
	recovered, err := service.Purchase(f.ctx, f.purchase.UserID, v1.Offer.OfferID, "financial-test-order")
	if err != nil {
		t.Fatal(err)
	}
	if got := host.started[f.purchase.UserID]; len(got) != 2 || got[0] != "1" || got[1] != "1" {
		t.Fatalf("recovery dispatched another revision: %v", got)
	}
	if recovered.ID != f.purchase.ID || recovered.Catalog.Offer.Version != "1" || recovered.SDKIntentID != "intent-"+strconv.FormatInt(f.purchase.UserID, 10) {
		t.Fatalf("recovery replaced the original purchase: %+v", recovered)
	}

	// The initial payment and a renewal settle on the saved version 1 terms.
	for index := range 2 {
		if receipt := f.receive(t, f.complete(t, index, 1)); receipt.Disposition != "applied" {
			t.Fatalf("version 1 evidence %d: %+v", index, receipt)
		}
	}
	if f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL
AND paid_terms->>'offerVersion'='1' AND (paid_terms->>'maxOutputTokens')::int=128 AND (paid_terms->>'maxAccepted')::int=1`) != 2 ||
		f.count(t, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND paid_terms->>'offerVersion'<>'1'`) != 0 {
		t.Fatal("version 1 grants did not keep their saved terms")
	}
	current, err := service.Current(f.ctx, f.purchase.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Catalog.Offer.Version != "1" || current.Catalog.Terms.MaxOutputTokens != v1.Terms.MaxOutputTokens || current.PaidUntil == nil ||
		!current.PaidUntil.Equal(time.Date(2026, time.December, 1, 0, 0, 0, 123456000, time.UTC)) {
		t.Fatalf("current view lost the version 1 renewal: %+v", current)
	}

	// No in-place upgrade: the paid payer cannot start a version 2 purchase.
	if _, err := service.Purchase(f.ctx, f.purchase.UserID, v2.Offer.OfferID, "replacement-upgrade-request"); !errors.Is(err, payment.ErrNativePurchaseExists) {
		t.Fatalf("paid version 1 payer started another purchase: %v", err)
	}
	result, err := service.Manage(f.ctx, f.purchase.UserID, "cancel", "replacement-cancel-request")
	if err != nil || result.State != "succeeded" || len(host.managed) != 1 || host.managed[0] != "cancel:1" {
		t.Fatalf("cancel did not use the version 1 binding: %+v %v %v", result, host.managed, err)
	}
	if current, err = service.Current(f.ctx, f.purchase.UserID); err != nil || current.State != "cancel_scheduled" || current.Catalog.Offer.Version != "1" {
		t.Fatalf("cancellation changed the saved revision: %+v %v", current, err)
	}

	// Another payer buys the replacement revision.
	var buyer int64
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO users(email,password_hash,username) VALUES($1,'synthetic-unused-password','Native replacement fixture') RETURNING id`, uuid.NewString()+"@native.invalid").Scan(&buyer); err != nil {
		t.Fatal(err)
	}
	fresh, err := service.Purchase(f.ctx, buyer, v2.Offer.OfferID, "replacement-new-request")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Catalog.Offer.Version != "2" || fresh.Catalog.Terms.MaxOutputTokens != v2.Terms.MaxOutputTokens || fresh.Catalog.Terms.MaxAccepted != 4 ||
		len(host.started[buyer]) != 1 || host.started[buyer][0] != "2" {
		t.Fatalf("new purchase did not receive version 2: %+v %v", fresh.Catalog, host.started[buyer])
	}
}

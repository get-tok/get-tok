//go:build integration

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_plan_change_integration_test.go checks change_plan management requests
// and the paid-grant guard of migration 337 against the migrated PostgreSQL
// schema. Each case buys the fixture's middle plan and changes it through the
// production service, store and a scripted payment host, so refusals, stored
// keys and the pending downgrade are read back from the database.

// nativePlanCatalog holds four ranked monthly plans around the purchased one.
type nativePlanCatalog struct {
	basic payment.NativeCatalogOffer // Cheaper plan, rank 5: a downgrade target.
	lite  payment.NativeCatalogOffer // Purchased plan, rank 10.
	std   payment.NativeCatalogOffer // Dearer plan, rank 20: an upgrade target.
	max   payment.NativeCatalogOffer // Dearest plan, rank 30: a second upgrade target.
}

// nativePlanChangeHostFixture answers plan changes like the payment host would.
// The billing follows the plan ranks; failures maps an offer to the number of
// lost responses before its change succeeds, answers replaces the rank rule's
// answer for an offer with a raw one, and calls counts every request.
type nativePlanChangeHostFixture struct {
	mu       sync.Mutex                          // Serializes concurrent plan change calls.
	plans    nativePlanCatalog                   // Ranked plans the billing rule reads.
	failures map[string]int                      // Remaining lost responses per target offer.
	answers  map[string]payment.NativePlanChange // Raw host answer per target offer after lost responses.
	calls    map[string]int                      // ChangePlan calls per stored management key.
}

// Start is never needed: the payer's purchase is prepared directly in the store.
func (h *nativePlanChangeHostFixture) Start(context.Context, payment.NativePurchase) (payment.NativeCheckout, error) {
	return payment.NativeCheckout{}, errors.New("unexpected checkout in the plan change scenario")
}

// Manage is never needed: the plan change scenario sends no cancellation or payment update.
func (h *nativePlanChangeHostFixture) Manage(context.Context, payment.NativePurchase, string, string) (payment.NativeCheckout, error) {
	return payment.NativeCheckout{}, errors.New("unexpected management action in the plan change scenario")
}

// Refresh is never needed: only the one-time scope recovers lost notifications by provider reads.
func (h *nativePlanChangeHostFixture) Refresh(context.Context, payment.NativePurchase) error {
	return errors.New("unexpected provider refresh in the plan change scenario")
}

// ChangePlan records the call and answers with the rank rule's billing, after
// losing the configured number of responses for the target as transport failures.
func (h *nativePlanChangeHostFixture) ChangePlan(_ context.Context, purchase payment.NativePurchase, key, offerID string) (payment.NativePlanChange, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls[key]++
	if h.failures[offerID] > 0 {
		h.failures[offerID]--
		return payment.NativePlanChange{}, errors.New("synthetic lost response")
	}
	if answer, ok := h.answers[offerID]; ok {
		return answer, nil
	}
	ranks := map[string]int64{}
	for _, plan := range []payment.NativeCatalogOffer{h.plans.basic, h.plans.lite, h.plans.std, h.plans.max} {
		ranks[plan.Offer.OfferID] = *plan.Offer.PlanRank
	}
	if ranks[offerID] > ranks[purchase.PaidPlan().Offer.OfferID] {
		return payment.NativePlanChange{State: "succeeded", Billing: "prorated_now"}, nil
	}
	return payment.NativePlanChange{State: "succeeded", Billing: "next_renewal"}, nil
}

// newNativePlanChangeFixture buys the ranked lite plan for a new payer and adds
// the basic, std and max plans, each with its own subscription plan row and price.
// The purchase and its order keep the ranked offer, as a purchase made from a
// ranked catalog does, so a change back to lite names the purchased offer.
func newNativePlanChangeFixture(t *testing.T) (*nativeFinancialFixture, nativePlanCatalog) {
	t.Helper()
	f := newNativeFinancialFixture(t)
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET offer=jsonb_set(offer,'{planRank}','10') WHERE id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE payment_orders SET plan_snapshot=jsonb_set(plan_snapshot,'{offer,planRank}','10') WHERE id=$1`, f.purchase.OrderID); err != nil {
		t.Fatal(err)
	}
	rank := int64(10)
	f.purchase.Catalog.Offer.PlanRank = &rank
	lite := f.purchase.Catalog
	return f, nativePlanCatalog{
		basic: f.planOffer(t, "monthly-basic", 5, "500", 4, "pri_01j00000000000000000000005"),
		lite:  lite,
		std:   f.planOffer(t, "monthly-std", 20, "2000", 30, "pri_01j00000000000000000000020"),
		max:   f.planOffer(t, "monthly-max", 30, "4000", 60, "pri_01j00000000000000000000030"),
	}
}

// planOffer adds one ranked monthly catalog plan with the fixture payer's groups and models.
func (f *nativeFinancialFixture) planOffer(t *testing.T, offerID string, rank int64, price string, allowance float64, priceRef string) payment.NativeCatalogOffer {
	t.Helper()
	var planID int64
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO subscription_plans(name,price,monthly_limit_usd) VALUES($1,10,10) RETURNING id`, offerID).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	offer := f.purchase.Catalog
	offer.PlanID, offer.ExpectedMinorUnits, offer.AllowanceUSD = planID, price, allowance
	offer.Offer.OfferID, offer.Offer.PlanRank = offerID, &rank
	offer.Offer.Lines = []payment.NativeOfferLine{{ProviderPriceRef: priceRef, BenefitSlotID: "native_allowance", Quantity: 1}}
	offer.Terms.PlanName, offer.Terms.OfferID = "Native "+offerID, offerID
	daily := allowance / 2
	offer.DailyLimitUSD = &daily
	return offer
}

// activateUntil applies the initial paid cycle so the purchase is active and paid
// until ends, with a one-month period that started before now.
func (f *nativeFinancialFixture) activateUntil(t *testing.T, ends time.Time) *payment.NativeEvidenceEnvelope {
	t.Helper()
	ends = ends.UTC().Truncate(time.Microsecond)
	initial := f.complete(t, 0, 1)
	initial.Completion.Lines[0].Period = &payment.NativePaidInterval{StartsAt: ends.AddDate(0, -1, 0).Format(time.RFC3339Nano), EndsAt: ends.Format(time.RFC3339Nano)}
	if receipt := f.receive(t, initial); receipt.Disposition != "applied" {
		t.Fatalf("initial disposition %q", receipt.Disposition)
	}
	return initial
}

// planService builds the production coordinator over the fixture store with all
// four plans; open sets the plan change flag of the only scope.
func (f *nativeFinancialFixture) planService(t *testing.T, plans nativePlanCatalog, host *nativePlanChangeHostFixture, open bool) *payment.NativeRecurring {
	t.Helper()
	service, err := payment.NewNativeRecurring(payment.NativePaymentConnection{
		Store: f.store, Host: host, Scope: f.scope, Enabled: true, PlanChanges: open,
		Offers: []payment.NativeCatalogOffer{plans.basic, plans.lite, plans.std, plans.max},
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// newPlanHost returns a host fixture for the fixture plans with no lost responses.
func newPlanHost(plans nativePlanCatalog) *nativePlanChangeHostFixture {
	return &nativePlanChangeHostFixture{plans: plans, failures: map[string]int{}, answers: map[string]payment.NativePlanChange{}, calls: map[string]int{}}
}

// TestNativePaymentsPlanChangeRequestIsIdempotent changes plans through the
// service with the flag off and on. Off refuses like closed checkout and never
// calls the host; on, a lost response stays unknown until the same key is
// retried, a repeated key returns its stored outcome without another call, the
// same key for another target is a conflict, and a new key waits for the
// evidence of the accepted change (change_pending).
func TestNativePaymentsPlanChangeRequestIsIdempotent(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.activateUntil(t, time.Now().Add(10*24*time.Hour))
	host := newPlanHost(plans)
	user := f.purchase.UserID
	closed := f.planService(t, plans, host, false)
	if _, err := closed.ChangePlan(f.ctx, user, "monthly-std", "plan-change-key-0001"); !errors.Is(err, payment.ErrNativePaymentsDisabled) || closed.PlanChangesEnabled() {
		t.Fatalf("closed plan changes answered %v", err)
	}
	if current, err := closed.Current(f.ctx, user); err != nil || current.PlanChangeBlocked != "" || current.PlanChange != nil {
		t.Fatalf("closed plan changes exposed state: %+v %v", current, err)
	}
	service := f.planService(t, plans, host, true)
	stored := payment.NativeManagementKey(user, "plan-change-key-0001")
	host.failures["monthly-std"] = 1
	lost, err := service.ChangePlan(f.ctx, user, "monthly-std", "plan-change-key-0001")
	if err != nil || lost.State != "unknown" {
		t.Fatalf("lost response outcome %+v %v", lost, err)
	}
	current, err := service.Current(f.ctx, user)
	if err != nil || current.PlanChange == nil || current.PlanChange.State != "unknown" ||
		current.PlanChange.RequestKey != stored || current.PlanChange.Target.Offer.OfferID != "monthly-std" {
		t.Fatalf("current view lost the uncertain request: %+v %v", current, err)
	}
	first, err := service.ChangePlan(f.ctx, user, "monthly-std", "plan-change-key-0001")
	if err != nil || first != (payment.NativePlanChange{State: "succeeded", Billing: "prorated_now"}) {
		t.Fatalf("retried uncertain request %+v %v", first, err)
	}
	if host.calls[stored] != 2 {
		t.Fatal("the uncertain request was not replayed under its own key")
	}
	repeat, err := service.ChangePlan(f.ctx, user, "monthly-std", "plan-change-key-0001")
	if err != nil || repeat != first || host.calls[stored] != 2 {
		t.Fatalf("repeated upgrade outcome %+v %v after %d calls", repeat, err, host.calls[stored])
	}
	other, err := service.ChangePlan(f.ctx, user, "monthly-basic", "plan-change-key-0001")
	if err != nil || other != (payment.NativePlanChange{State: "rejected", Reason: "conflict"}) {
		t.Fatalf("other target under the same key %+v %v", other, err)
	}
	waiting, err := service.ChangePlan(f.ctx, user, "monthly-max", "plan-change-key-0002")
	if err != nil || waiting != (payment.NativePlanChange{State: "rejected", Reason: "change_pending"}) || host.calls[payment.NativeManagementKey(user, "plan-change-key-0002")] != 0 {
		t.Fatalf("new key while the upgrade waits for its charge %+v %v", waiting, err)
	}
	if current, err = service.Current(f.ctx, user); err != nil || current.PlanChangeBlocked != "change_pending" {
		t.Fatalf("blocked view %+v %v", current, err)
	}
	var requests int
	var target string
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*),max(target_catalog->'offer'->>'offerId') FROM gettok_native_management_requests
WHERE purchase_id=$1 AND kind='change_plan' AND state='succeeded' AND billing='prorated_now' AND confirmed_at IS NULL`, f.purchase.ID).Scan(&requests, &target); err != nil {
		t.Fatal(err)
	}
	if requests != 1 || target != "monthly-std" {
		t.Fatalf("stored %d succeeded requests for %q", requests, target)
	}
	if count := f.count(t, `SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND monthly_limit_usd<>10`); count != 0 {
		t.Fatal("a plan change request changed a grant before any payment evidence")
	}
}

// TestNativePaymentsPlanChangeRefusals refuses requests before anything is stored:
// inside the last 30 minutes before the renewal, while past due, once canceled,
// for the same or an unknown plan, any change while an accepted one waits for its
// confirmation, and an upgrade while a downgrade is pending; the browser view
// names the same block. Confirmed by lifecycle evidence, a
// downgrade and its cancellation set and clear the pending plan; a request 31
// minutes before the renewal still reaches the host.
func TestNativePaymentsPlanChangeRefusals(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	f.activateUntil(t, time.Now().Add(29*time.Minute))
	host := newPlanHost(plans)
	service := f.planService(t, plans, host, true)
	user := f.purchase.UserID
	refuse := func(offerID, key, reason string) {
		t.Helper()
		outcome, err := service.ChangePlan(f.ctx, user, offerID, key)
		if err != nil || outcome != (payment.NativePlanChange{State: "rejected", Reason: reason}) {
			t.Fatalf("%s for %s: %+v %v", key, offerID, outcome, err)
		}
	}
	refuse("monthly-std", "refused-cutoff-0001", "renewal_too_close")
	if current, err := service.Current(f.ctx, user); err != nil || current.PlanChangeBlocked != "renewal_too_close" {
		t.Fatalf("blocked view %+v %v", current, err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_paid_cycles SET ends_at=clock_timestamp()+interval '31 minutes' WHERE purchase_id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET state='past_due' WHERE id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	refuse("monthly-std", "refused-past-due-0001", "past_due")
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET state='cancel_scheduled' WHERE id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	refuse("monthly-std", "refused-canceled-0001", "unavailable")
	if current, err := service.Current(f.ctx, user); err != nil || current.PlanChangeBlocked != "unavailable" {
		t.Fatalf("blocked view of a canceled purchase %+v %v", current, err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET state='active' WHERE id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	refuse("monthly-v1", "refused-same-plan-01", "same_plan")
	refuse("monthly-unknown", "refused-catalog-0001", "catalog_mismatch")
	if count := f.count(t, `SELECT count(*) FROM gettok_native_management_requests m JOIN gettok_native_purchases p ON p.id=m.purchase_id WHERE p.user_id=$1`); count != 0 || len(host.calls) != 0 {
		t.Fatalf("refusals stored %d requests and called the host %d times", count, len(host.calls))
	}
	if outcome, err := service.ChangePlan(f.ctx, user, "monthly-basic", "downgrade-request-01"); err != nil || outcome.Billing != "next_renewal" {
		t.Fatalf("downgrade 31 minutes before renewal %+v %v", outcome, err)
	}
	refuse("monthly-std", "refused-waiting-0001", "change_pending")
	current, err := service.Current(f.ctx, user)
	if err != nil || current.PaidUntil == nil || current.PendingCatalog != nil {
		t.Fatalf("unconfirmed downgrade view %+v %v", current, err)
	}
	ends := *current.PaidUntil
	downgrade := f.bindingChange("next_renewal", plans.lite.Offer, plans.basic.Offer, ends, true)
	f.receive(t, f.planLifecycle(t, 1, plans.lite.Offer, downgrade))
	current, err = service.Current(f.ctx, user)
	if err != nil || current.PendingCatalog == nil || current.PendingCatalog.Offer.OfferID != "monthly-basic" || current.PendingEffectiveAt == nil ||
		!current.PendingEffectiveAt.Equal(ends) || current.PlanChangeBlocked != "downgrade_pending" || current.PaidPlan().Offer.OfferID != "monthly-v1" {
		t.Fatalf("pending downgrade view %+v %v", current, err)
	}
	refuse("monthly-std", "refused-pending-0001", "downgrade_pending")
	refuse("monthly-basic", "refused-pending-0002", "same_plan")
	if outcome, err := service.ChangePlan(f.ctx, user, "monthly-v1", "cancel-downgrade-001"); err != nil || outcome.Billing != "next_renewal" {
		t.Fatalf("downgrade cancellation %+v %v", outcome, err)
	}
	cancel := f.bindingChange("next_renewal", plans.basic.Offer, plans.lite.Offer, ends, true)
	f.receive(t, f.planLifecycle(t, 2, plans.lite.Offer, downgrade, cancel))
	if current, err = service.Current(f.ctx, user); err != nil || current.PendingCatalog != nil || current.PendingEffectiveAt != nil || current.PlanChangeBlocked != "" {
		t.Fatalf("canceled downgrade still pending: %+v %v", current, err)
	}
	refuse("monthly-v1", "refused-same-plan-02", "same_plan")
}

// TestNativePaymentsPlanChangeKeepsADispatchedRequestOpen loses the host's answer
// to an upgrade, then gets answers that do not come from its operation: unsupported
// after the host's plan changes were switched off, and the SDK's unavailable. The
// request stays unknown, so the charge Paddle may already have collected is still
// granted, and the retry then returns that outcome without calling the host. The
// same unsupported answer to a new key is a final refusal.
func TestNativePaymentsPlanChangeKeepsADispatchedRequestOpen(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	f.activateUntil(t, ends)
	host := newPlanHost(plans)
	service := f.planService(t, plans, host, true)
	user := f.purchase.UserID
	unknown := payment.NativePlanChange{State: "unknown"}
	host.answers["monthly-std"] = payment.NativePlanChange{State: "unsupported"}
	f.changePlan(t, service, "monthly-std", "switched-off-new-01", payment.NativePlanChange{State: "rejected", Reason: "unavailable"})
	host.failures["monthly-std"] = 1
	f.changePlan(t, service, "monthly-std", "dispatched-upgrade-01", unknown)
	f.changePlan(t, service, "monthly-std", "dispatched-upgrade-01", unknown)
	host.answers["monthly-std"] = payment.NativePlanChange{State: "rejected", Reason: "unavailable"}
	f.changePlan(t, service, "monthly-std", "dispatched-upgrade-01", unknown)
	if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
		t.Fatalf("upgrade charge of the open request %+v", receipt)
	}
	if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.limit != "20.00000000" || grant.plan != plans.std.PlanID {
		t.Fatalf("grant after the charge %+v", grant)
	}
	f.changePlan(t, service, "monthly-std", "dispatched-upgrade-01", payment.NativePlanChange{State: "succeeded", Billing: "prorated_now"})
	if calls := host.calls[payment.NativeManagementKey(user, "dispatched-upgrade-01")]; calls != 3 || host.calls[payment.NativeManagementKey(user, "switched-off-new-01")] != 1 {
		t.Fatalf("host calls %+v", host.calls)
	}
}

// TestNativePaymentsPlanChangeGuard updates a paid grant directly to show that the
// database guard, not only the Go code, limits the amendment. Without the marker,
// with a wrong amount, with a row committed by an earlier transaction or applied a
// second time in its own transaction the update fails; the exact amendment and the
// exact withdrawal of the unused extra pass, and the withdrawal applies only once.
// A second charge row for the same request is refused by its unique key.
func TestNativePaymentsPlanChangeGuard(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.activateUntil(t, time.Now().Add(10*24*time.Hour))
	var grant int64
	if err := f.db.QueryRowContext(f.ctx, `SELECT id FROM user_subscriptions WHERE user_id=$1`, f.purchase.UserID).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	source, err := json.Marshal(plans.lite)
	if err != nil {
		t.Fatal(err)
	}
	target, err := json.Marshal(plans.std)
	if err != nil {
		t.Fatal(err)
	}
	// Every attempt inserts its own request and one plan change row at rate 0.5, so
	// extra = (30-10)*0.5 = 10; a failed attempt rolls both back.
	amend := `UPDATE user_subscriptions g SET monthly_limit_usd=g.monthly_limit_usd+$2::numeric,plan_id=(c.target_catalog->>'planId')::bigint,
paid_terms=c.target_catalog->'terms',daily_limit_usd=(c.target_catalog->>'dailyLimitUsd')::numeric,weekly_limit_usd=(c.target_catalog->>'weeklyLimitUsd')::numeric
FROM gettok_native_plan_changes c WHERE c.id=$1 AND g.id=c.grant_id`
	attempt := func(name string, commitRow bool, marker string, extra string, times int) error {
		t.Helper()
		tx, err := f.db.BeginTx(f.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		key := payment.NativeManagementKey(f.purchase.UserID, "guard-request-"+name)
		if _, err := tx.ExecContext(f.ctx, `INSERT INTO gettok_native_management_requests(purchase_id,request_key,kind,target_catalog,state,billing)
VALUES($1,$2,'change_plan',$3::jsonb,'succeeded','prorated_now')`, f.purchase.ID, key, string(target)); err != nil {
			t.Fatal(err)
		}
		order, err := createNativeOrder(f.ctx, tx, f.purchase.UserID, plans.std, "1000", "guard-"+name, "COMPLETED", "txn_guard_"+name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(f.ctx, `INSERT INTO gettok_native_plan_changes(id,financial_scope,purchase_id,request_key,grant_id,transaction_ref,operation_id,order_id,minor_units,source_catalog,target_catalog,rate,extra_usd)
VALUES($1,$2,$3,$4,$5,$6,$1,$7,'1000',$8::jsonb,$9::jsonb,'0.5',10)`, name, payment.NativeFinancialScope(f.scope), f.purchase.ID, key, grant, "txn_guard_"+name, order, string(source), string(target)); err != nil {
			t.Fatal(err)
		}
		if commitRow {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if tx, err = f.db.BeginTx(f.ctx, nil); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
		}
		if marker != "" {
			if _, err := tx.ExecContext(f.ctx, `SELECT set_config('gettok.native_plan_change',$1,true)`, marker); err != nil {
				t.Fatal(err)
			}
		}
		for range times {
			if _, err := tx.ExecContext(f.ctx, amend, name, extra); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	immutable := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "externally paid grant terms are immutable")
	}
	if err := attempt("no-marker", false, "", "10", 1); !immutable(err) {
		t.Fatalf("amendment without the marker: %v", err)
	}
	if err := attempt("wrong-amount", false, "wrong-amount", "11", 1); !immutable(err) {
		t.Fatalf("amendment by a wrong amount: %v", err)
	}
	if err := attempt("other-marker", false, "no-such-row", "10", 1); !immutable(err) {
		t.Fatalf("amendment naming another row: %v", err)
	}
	if err := attempt("earlier-row", true, "earlier-row", "10", 1); !immutable(err) {
		t.Fatalf("amendment for a row of an earlier transaction: %v", err)
	}
	// The first update moves the grant to the target plan, so the row's source no longer matches.
	if err := attempt("twice", false, "twice", "10", 2); !immutable(err) {
		t.Fatalf("amendment applied twice: %v", err)
	}
	if err := attempt("exact", false, "exact", "10", 1); err != nil {
		t.Fatalf("exact amendment refused: %v", err)
	}
	var limit, daily float64
	var planID int64
	var terms []byte
	if err := f.db.QueryRowContext(f.ctx, `SELECT monthly_limit_usd,daily_limit_usd,plan_id,paid_terms FROM user_subscriptions WHERE id=$1`, grant).Scan(&limit, &daily, &planID, &terms); err != nil {
		t.Fatal(err)
	}
	if limit != 20 || daily != 15 || planID != plans.std.PlanID || !strings.Contains(string(terms), `"offerId": "monthly-std"`) {
		t.Fatalf("amended grant limit %v daily %v plan %d terms %s", limit, daily, planID, terms)
	}
	// One request funds at most one charge: a second transaction with its own order is refused.
	if _, err := f.db.ExecContext(f.ctx, `WITH o AS (INSERT INTO payment_orders(user_id,user_email,user_name,amount,pay_amount,payment_type,payment_trade_no,order_type,plan_id,provider_key,status,expires_at,plan_snapshot,billing_snapshot,out_trade_no)
SELECT user_id,user_email,user_name,amount,pay_amount,payment_type,'txn_guard_second',order_type,plan_id,provider_key,status,expires_at,plan_snapshot,billing_snapshot,'guard-second'
FROM payment_orders WHERE out_trade_no='guard-exact' RETURNING id)
INSERT INTO gettok_native_plan_changes(id,financial_scope,purchase_id,request_key,grant_id,transaction_ref,operation_id,order_id,minor_units,source_catalog,target_catalog,rate,extra_usd)
SELECT 'second',c.financial_scope,c.purchase_id,c.request_key,c.grant_id,'txn_guard_second','second',o.id,c.minor_units,c.source_catalog,c.target_catalog,c.rate,c.extra_usd
FROM gettok_native_plan_changes c,o WHERE c.id='exact'`); err == nil || !strings.Contains(err.Error(), "gettok_native_plan_changes_purchase_id_request_key_key") {
		t.Fatalf("second charge for one request: %v", err)
	}
	// withdraw records a withdrawal of amount with the limit it leaves, as the
	// evidence transaction does, then lowers the grant by amount the given times.
	withdraw := func(amount string, times int) error {
		t.Helper()
		tx, err := f.db.BeginTx(f.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(f.ctx, `UPDATE gettok_native_plan_changes c SET withdrawn_usd=$2::numeric,withdrawn_limit_usd=g.monthly_limit_usd-$2::numeric,
withdrawn_at=clock_timestamp(),withdrawn_xact=pg_current_xact_id() FROM user_subscriptions g WHERE c.id=$1 AND g.id=c.grant_id`, "exact", amount); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(f.ctx, `SELECT set_config('gettok.native_plan_change','exact',true)`); err != nil {
			t.Fatal(err)
		}
		for range times {
			if _, err := tx.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_limit_usd=monthly_limit_usd-$2::numeric WHERE id=$1`, grant, amount); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	// With nothing used, limit 20 covers the extra of 10 twice; only one withdrawal applies.
	if err := withdraw("10", 2); !immutable(err) {
		t.Fatalf("withdrawal applied twice: %v", err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=13.0000000001 WHERE id=$1`, grant); err != nil {
		t.Fatal(err)
	}
	// Usage 13.0000000001 rounds up to 13.00000001, so 6.99999999 of the extra is unused.
	if err := withdraw("10", 1); !immutable(err) {
		t.Fatalf("withdrawal below usage: %v", err)
	}
	if err := withdraw("6.99999999", 1); err != nil {
		t.Fatalf("exact withdrawal refused: %v", err)
	}
	if err := f.db.QueryRowContext(f.ctx, `SELECT monthly_limit_usd FROM user_subscriptions WHERE id=$1`, grant).Scan(&limit); err != nil {
		t.Fatal(err)
	}
	if limit != 13.00000001 {
		t.Fatalf("withdrawn grant limit %v", limit)
	}
}

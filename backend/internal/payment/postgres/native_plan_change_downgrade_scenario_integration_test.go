//go:build integration

package postgres

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_plan_change_downgrade_scenario_integration_test.go checks renewal-time plan changes
// and plan change evidence delivered out of order against the migrated PostgreSQL
// schema, through the production service, store and evidence receiver.
//
// Each case buys the fixture's lite plan, asks for changes through the scripted
// host, and then delivers SDK lifecycle observations whose binding lists its plan
// changes, renewals and upgrade charges in the order under test. Pending plans,
// grants, receipts and request states are read back from the database.

// bindingChange is one entry of the SDK binding's planChanges history for a change
// asked in the paid period that ends at ends; confirmed adds its confirming version.
func (f *nativeFinancialFixture) bindingChange(billing string, source, target payment.NativeOffer, ends time.Time, confirmed bool) map[string]any {
	ends = ends.UTC()
	change := map[string]any{
		"billing": billing, "sourceOffer": source, "targetOffer": target, "requestedAt": ends.AddDate(0, 0, -5).Format(time.RFC3339Nano),
		"operationId": "operation-" + target.OfferID, "providerSubscriptionRef": fmt.Sprintf("sub_%026d", f.purchase.UserID),
		"period": map[string]string{"startsAt": ends.AddDate(0, -1, 0).Format(time.RFC3339Nano), "endsAt": ends.Format(time.RFC3339Nano)},
	}
	if confirmed {
		change["confirmedVersion"] = ends.AddDate(0, 0, -5).Format(time.RFC3339Nano)
	}
	return change
}

// planLifecycle returns an active lifecycle observation at revision whose binding
// follows offer and carries changes as its plan change history, oldest first.
func (f *nativeFinancialFixture) planLifecycle(t *testing.T, revision int64, offer payment.NativeOffer, changes ...map[string]any) *payment.NativeEvidenceEnvelope {
	t.Helper()
	message := f.lifecycle(t, revision, fmt.Sprintf("2026-12-01T00:%02d:00.000001Z", revision), "active", false)
	var binding map[string]any
	if err := json.Unmarshal(message.Binding, &binding); err != nil {
		t.Fatal(err)
	}
	binding["offer"], binding["planChanges"] = offer, changes
	raw, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	message.Binding = raw
	return message
}

// renewalAt returns one revision of the renewal paid by transaction index at the
// full price of plan, for the month that starts at starts.
func (f *nativeFinancialFixture) renewalAt(t *testing.T, index int, revision int64, plan payment.NativeCatalogOffer, starts time.Time) *payment.NativeEvidenceEnvelope {
	t.Helper()
	message := f.complete(t, index, revision)
	fact := message.Completion
	price := payment.NativeMoney{Currency: "USD", MinorUnits: plan.ExpectedMinorUnits}
	zero := payment.NativeMoney{Currency: "USD", MinorUnits: "0"}
	fact.Offer, fact.Total = plan.Offer, price
	fact.Lines[0].Amount = price
	fact.Lines[0].Breakdown = &payment.NativeLineBreakdown{Subtotal: price, Discount: zero, Tax: zero}
	fact.Lines[0].Period = &payment.NativePaidInterval{StartsAt: starts.UTC().Format(time.RFC3339Nano), EndsAt: starts.UTC().AddDate(0, 1, 0).Format(time.RFC3339Nano)}
	return message
}

// disposition reads the stored disposition of a delivered message.
func (f *nativeFinancialFixture) disposition(t *testing.T, message *payment.NativeEvidenceEnvelope) string {
	t.Helper()
	var disposition string
	if err := f.db.QueryRowContext(f.ctx, `SELECT disposition FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id=$2`,
		f.producer, message.MessageID).Scan(&disposition); err != nil {
		t.Fatal(err)
	}
	return disposition
}

// changePlan asks the service for a change to offerID under key and requires want.
func (f *nativeFinancialFixture) changePlan(t *testing.T, service *payment.NativeRecurring, offerID, key string, want payment.NativePlanChange) {
	t.Helper()
	if outcome, err := service.ChangePlan(f.ctx, f.purchase.UserID, offerID, key); err != nil || outcome != want {
		t.Fatalf("change to %s under %s: %+v %v", offerID, key, outcome, err)
	}
}

// TestNativePaymentsPlanChangeDowngradeRenewsAtTheLowerPlan is design test 5. The
// host's answer schedules nothing; a lifecycle observation confirming the downgrade
// does, and the renewal at the lower price then grants and switches to the lower
// plan. A refund of that renewal holds only its own grant.
func TestNativePaymentsPlanChangeDowngradeRenewsAtTheLowerPlan(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	ends := time.Now().UTC().Truncate(time.Microsecond).Add(10 * 24 * time.Hour)
	f.activateUntil(t, ends)
	host := newPlanHost(plans)
	service := f.planService(t, plans, host, true)
	user := f.purchase.UserID
	key := payment.NativeManagementKey(user, "downgrade-request-01")
	scheduled := payment.NativePlanChange{State: "succeeded", Billing: "next_renewal"}
	f.changePlan(t, service, "monthly-basic", "downgrade-request-01", scheduled)
	current, err := service.Current(f.ctx, user)
	if err != nil || current.PendingCatalog != nil || current.PlanChangeBlocked != "change_pending" || current.PlanChange == nil || current.PlanChange.State != "succeeded" {
		t.Fatalf("the host answer scheduled the downgrade: %+v %v", current, err)
	}
	unconfirmed := f.bindingChange("next_renewal", plans.lite.Offer, plans.basic.Offer, ends, false)
	if receipt := f.receive(t, f.planLifecycle(t, 1, plans.lite.Offer, unconfirmed)); receipt.Disposition != "observed" {
		t.Fatalf("unconfirmed lifecycle %+v", receipt)
	}
	if current, err = service.Current(f.ctx, user); err != nil || current.PendingCatalog != nil || current.PlanChangeBlocked != "change_pending" {
		t.Fatalf("an unconfirmed downgrade was scheduled: %+v %v", current, err)
	}
	confirmed := f.bindingChange("next_renewal", plans.lite.Offer, plans.basic.Offer, ends, true)
	if receipt := f.receive(t, f.planLifecycle(t, 2, plans.lite.Offer, confirmed)); receipt.Disposition != "observed" {
		t.Fatalf("confirming lifecycle %+v", receipt)
	}
	current, err = service.Current(f.ctx, user)
	if err != nil || current.PendingCatalog == nil || current.PendingCatalog.Offer.OfferID != "monthly-basic" || current.PendingEffectiveAt == nil ||
		!current.PendingEffectiveAt.Equal(ends) || current.PendingRequestKey != key || current.PlanChangeBlocked != "downgrade_pending" || current.PaidPlan().Offer.OfferID != "monthly-v1" {
		t.Fatalf("confirmed downgrade view %+v %v", current, err)
	}
	if receipt := f.receive(t, f.renewalAt(t, 1, 1, plans.basic, ends)); receipt.Disposition != "applied" {
		t.Fatalf("renewal at the pending plan %+v", receipt)
	}
	if grant := f.grantFrom(t, ends); grant.limit != "4.00000000" || grant.daily != "2.00000000" || grant.plan != plans.basic.PlanID || grant.offer != "monthly-basic" || grant.hold != "" {
		t.Fatalf("renewed grant %+v", grant)
	}
	var amount string
	if err := f.db.QueryRowContext(f.ctx, `SELECT (o.amount*100)::bigint::text FROM gettok_native_paid_cycles c JOIN payment_orders o ON o.id=c.order_id
WHERE c.purchase_id=$1 AND c.starts_at=$2`, f.purchase.ID, ends).Scan(&amount); err != nil || amount != "500" {
		t.Fatalf("renewal order amount %q %v", amount, err)
	}
	current, err = service.Current(f.ctx, user)
	if err != nil || current.PaidPlan().Offer.OfferID != "monthly-basic" || current.PendingCatalog != nil || current.PendingEffectiveAt != nil ||
		current.PendingRequestKey != "" || current.PlanChangeBlocked != "" {
		t.Fatalf("purchase after the downgrade renewal %+v %v", current, err)
	}
	// A later observation still lists the change, which belongs to a period that already renewed.
	if receipt := f.receive(t, f.planLifecycle(t, 3, plans.basic.Offer, confirmed)); receipt.Disposition != "observed" {
		t.Fatalf("later lifecycle %+v", receipt)
	}
	if current, err = service.Current(f.ctx, user); err != nil || current.PendingCatalog != nil || current.PaidPlan().Offer.OfferID != "monthly-basic" {
		t.Fatalf("a repeated confirmation scheduled the downgrade again: %+v %v", current, err)
	}
	f.changePlan(t, service, "monthly-basic", "downgrade-request-01", scheduled)
	if host.calls[key] != 1 {
		t.Fatalf("host called %d times for one downgrade", host.calls[key])
	}
	refund := f.renewalAt(t, 1, 2, plans.basic, ends)
	refund.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
	f.receiveHeld(t, refund, "adverse_evidence")
	if grant := f.grantFrom(t, ends); grant.hold != "payments:"+refund.MessageID || grant.limit != "4.00000000" || grant.plan != plans.basic.PlanID {
		t.Fatalf("refunded renewal grant %+v", grant)
	}
	if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.hold != "" || grant.plan != plans.lite.PlanID {
		t.Fatalf("the refund touched the previous period %+v", grant)
	}
}

// TestNativePaymentsPlanChangeCanceledDowngradeRenewsAtTheCurrentPlan cancels a
// confirmed downgrade. A renewal at the current price that arrives before the
// cancel's confirmation is held; the confirmation clears the pending plan and
// replays that renewal, which then grants the current plan.
func TestNativePaymentsPlanChangeCanceledDowngradeRenewsAtTheCurrentPlan(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	ends := time.Now().UTC().Truncate(time.Microsecond).Add(10 * 24 * time.Hour)
	f.activateUntil(t, ends)
	service := f.planService(t, plans, newPlanHost(plans), true)
	user := f.purchase.UserID
	scheduled := payment.NativePlanChange{State: "succeeded", Billing: "next_renewal"}
	f.changePlan(t, service, "monthly-basic", "downgrade-request-02", scheduled)
	downgrade := f.bindingChange("next_renewal", plans.lite.Offer, plans.basic.Offer, ends, true)
	f.receive(t, f.planLifecycle(t, 1, plans.lite.Offer, downgrade))
	f.changePlan(t, service, "monthly-v1", "cancel-downgrade-02", scheduled)
	current, err := service.Current(f.ctx, user)
	if err != nil || current.PendingCatalog == nil || current.PlanChangeBlocked != "change_pending" {
		t.Fatalf("the cancel answer cleared the pending plan: %+v %v", current, err)
	}
	renewal := f.renewalAt(t, 1, 1, plans.lite, ends)
	f.receiveHeld(t, renewal, "plan_change_pending_mismatch")
	cancel := f.bindingChange("next_renewal", plans.basic.Offer, plans.lite.Offer, ends, true)
	if receipt := f.receive(t, f.planLifecycle(t, 2, plans.lite.Offer, downgrade, cancel)); receipt.Disposition != "observed" {
		t.Fatalf("confirming cancel lifecycle %+v", receipt)
	}
	if got := f.disposition(t, renewal); got != "applied" {
		t.Fatalf("held renewal after the cancel confirmation: %s", got)
	}
	if grant := f.grantFrom(t, ends); grant.limit != "10.00000000" || grant.plan != plans.lite.PlanID || grant.offer != "monthly-v1" || grant.hold != "" {
		t.Fatalf("renewed grant %+v", grant)
	}
	current, err = service.Current(f.ctx, user)
	if err != nil || current.PaidPlan().Offer.OfferID != "monthly-v1" || current.PlanCatalog != nil || current.PendingCatalog != nil || current.PlanChangeBlocked != "" {
		t.Fatalf("purchase after the canceled downgrade %+v %v", current, err)
	}
	if confirmed := f.count(t, `SELECT count(*) FROM gettok_native_management_requests m JOIN gettok_native_purchases p ON p.id=m.purchase_id
WHERE p.user_id=$1 AND m.confirmed_at IS NOT NULL AND m.state='succeeded' AND m.billing='next_renewal'`); confirmed != 2 {
		t.Fatalf("%d confirmed renewal-time requests", confirmed)
	}
}

// TestNativePaymentsPlanChangeLostDowngradeReply loses the host's answer to a
// downgrade. The unknown request blocks new keys, the lifecycle confirmation makes
// it succeeded, and the retry under its key returns that outcome, the one Current
// shows, without calling the host again.
func TestNativePaymentsPlanChangeLostDowngradeReply(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	ends := time.Now().UTC().Truncate(time.Microsecond).Add(10 * 24 * time.Hour)
	f.activateUntil(t, ends)
	host := newPlanHost(plans)
	host.failures["monthly-basic"] = 1
	service := f.planService(t, plans, host, true)
	user := f.purchase.UserID
	key := payment.NativeManagementKey(user, "lost-downgrade-01")
	f.changePlan(t, service, "monthly-basic", "lost-downgrade-01", payment.NativePlanChange{State: "unknown"})
	current, err := service.Current(f.ctx, user)
	if err != nil || current.PlanChange == nil || current.PlanChange.State != "unknown" || current.PlanChangeBlocked != "change_pending" {
		t.Fatalf("lost downgrade view %+v %v", current, err)
	}
	f.changePlan(t, service, "monthly-std", "other-change-0001", payment.NativePlanChange{State: "rejected", Reason: "change_pending"})
	confirmed := f.bindingChange("next_renewal", plans.lite.Offer, plans.basic.Offer, ends, true)
	if receipt := f.receive(t, f.planLifecycle(t, 1, plans.lite.Offer, confirmed)); receipt.Disposition != "observed" {
		t.Fatalf("confirming lifecycle %+v", receipt)
	}
	scheduled := payment.NativePlanChange{State: "succeeded", Billing: "next_renewal"}
	f.changePlan(t, service, "monthly-basic", "lost-downgrade-01", scheduled)
	if host.calls[key] != 1 || host.calls[payment.NativeManagementKey(user, "other-change-0001")] != 0 {
		t.Fatalf("host calls %+v", host.calls)
	}
	current, err = service.Current(f.ctx, user)
	if err != nil || current.PlanChange == nil || current.PlanChange.State != scheduled.State || current.PlanChange.Billing != scheduled.Billing ||
		current.PendingRequestKey != key || current.PlanChangeBlocked != "downgrade_pending" {
		t.Fatalf("view after the confirmed lost downgrade %+v %v", current, err)
	}
}

// TestNativePaymentsPlanChangeRenewalWaitsForItsUpgrade holds renewals at a price
// the plan paid for now does not explain. A price no request names stays held; a
// renewal at a requested upgrade's price that arrives before the upgrade charge
// is granted once that charge is, by the replay its receipt triggers.
func TestNativePaymentsPlanChangeRenewalWaitsForItsUpgrade(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	f.activateUntil(t, ends)
	service := f.planService(t, plans, newPlanHost(plans), true)
	f.requestUpgrade(t, service, "monthly-std", "upgrade-before-renewal")
	unrecorded := f.renewalAt(t, 1, 1, plans.max, ends)
	f.receiveHeld(t, unrecorded, "plan_change_unrecorded_price")
	early := f.renewalAt(t, 2, 1, plans.std, ends)
	f.receiveHeld(t, early, "plan_change_unconfirmed")
	if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
		t.Fatalf("upgrade charge %+v", receipt)
	}
	if got := f.disposition(t, early); got != "applied" {
		t.Fatalf("renewal at the upgraded price after its charge: %s", got)
	}
	if got := f.disposition(t, unrecorded); got != "held" {
		t.Fatalf("renewal at an unrecorded price: %s", got)
	}
	if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.limit != "20.00000000" || grant.plan != plans.std.PlanID {
		t.Fatalf("upgraded grant %+v", grant)
	}
	if grant := f.grantFrom(t, ends); grant.limit != "30.00000000" || grant.plan != plans.std.PlanID || grant.offer != "monthly-std" {
		t.Fatalf("renewed grant %+v", grant)
	}
}

// TestNativePaymentsPlanChangeBlocksAndReordersUpgrades refuses a second change
// while the first upgrade's charge is not granted. Past that bound, a second
// upgrade's charge that arrives first waits for the first charge and is granted
// after it.
func TestNativePaymentsPlanChangeBlocksAndReordersUpgrades(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	f.activateUntil(t, ends)
	starts := ends.AddDate(0, -1, 0)
	host := newPlanHost(plans)
	service := f.planService(t, plans, host, true)
	user := f.purchase.UserID
	f.requestUpgrade(t, service, "monthly-std", "first-upgrade-01")
	f.changePlan(t, service, "monthly-max", "second-upgrade-01", payment.NativePlanChange{State: "rejected", Reason: "change_pending"})
	if current, err := service.Current(f.ctx, user); err != nil || current.PlanChangeBlocked != "change_pending" || host.calls[payment.NativeManagementKey(user, "second-upgrade-01")] != 0 {
		t.Fatalf("blocked view %+v %v", current, err)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_management_requests SET updated_at=clock_timestamp()-interval '73 hours' WHERE purchase_id=$1`, f.purchase.ID); err != nil {
		t.Fatal(err)
	}
	f.requestUpgrade(t, service, "monthly-max", "second-upgrade-02")
	second := f.upgradeFact(t, 6, 1, plans.std, plans.max, "0.4", "1600", "-800", now.Add(time.Hour), ends)
	f.receiveHeld(t, second, "plan_change_awaiting_source")
	if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
		t.Fatalf("first upgrade charge %+v", receipt)
	}
	if got := f.disposition(t, second); got != "applied" {
		t.Fatalf("second upgrade charge after the first: %s", got)
	}
	// 10 purchased, plus (30-10)*0.5 and (60-30)*0.4.
	if grant := f.grantFrom(t, starts); grant.limit != "32.00000000" || grant.plan != plans.max.PlanID || grant.hold != "" {
		t.Fatalf("grant after both upgrades %+v", grant)
	}
	if current, err := service.Current(f.ctx, user); err != nil || current.PaidPlan().Offer.OfferID != "monthly-max" || current.PlanChangeBlocked != "" {
		t.Fatalf("purchase after both upgrades %+v %v", current, err)
	}
}

// TestNativePaymentsPlanChangeEqualAllowanceUpgrade upgrades to a dearer plan with
// the same allowance. The extra is zero, so the limit stays while the plan, terms
// and daily limit switch to the target.
func TestNativePaymentsPlanChangeEqualAllowanceUpgrade(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	plans.max = f.planOffer(t, "monthly-same", 30, "1500", 10, "pri_01j00000000000000000000031")
	f.openPlanChanges(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	f.activateUntil(t, ends)
	starts := ends.AddDate(0, -1, 0)
	f.requestUpgrade(t, f.planService(t, plans, newPlanHost(plans), true), "monthly-same", "equal-allowance-01")
	if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.max, "0.5", "750", "-500", now, ends)); receipt.Disposition != "applied" {
		t.Fatalf("equal allowance upgrade %+v", receipt)
	}
	if grant := f.grantFrom(t, starts); grant.limit != "10.00000000" || grant.daily != "5.00000000" || grant.plan != plans.max.PlanID || grant.offer != "monthly-same" {
		t.Fatalf("grant after an equal allowance upgrade %+v", grant)
	}
	if all, paid := f.planChanges(t, "250"); all != 1 || paid != 1 || f.count(t, `SELECT count(*) FROM gettok_native_plan_changes c JOIN gettok_native_purchases p ON p.id=c.purchase_id
WHERE p.user_id=$1 AND c.extra_usd=0`) != 1 {
		t.Fatalf("%d plan change rows, %d with the expected order", all, paid)
	}
}

// TestNativePaymentsPlanChangeInvalidConfirmationKeepsTheStatus delivers a past_due
// lifecycle observation whose last confirmed change names another stream. The SDK
// repeats that entry in every later observation, so only the plan part is held for
// an operator: nothing is scheduled, but the status applies and blocks changes.
func TestNativePaymentsPlanChangeInvalidConfirmationKeepsTheStatus(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	ends := time.Now().UTC().Truncate(time.Microsecond).Add(10 * 24 * time.Hour)
	f.activateUntil(t, ends)
	service := f.planService(t, plans, newPlanHost(plans), true)
	f.changePlan(t, service, "monthly-basic", "foreign-confirmation-01", payment.NativePlanChange{State: "succeeded", Billing: "next_renewal"})
	foreign := f.bindingChange("next_renewal", plans.lite.Offer, plans.basic.Offer, ends, true)
	foreign["providerSubscriptionRef"] = "sub_another_stream"
	observation := f.planLifecycle(t, 1, plans.lite.Offer, foreign)
	observation.Observation = f.lifecycle(t, 1, "2026-12-01T00:01:00.000001Z", "past_due", false).Observation
	f.receiveHeld(t, observation, "subscription_plan_change_invalid")
	current, err := service.Current(f.ctx, f.purchase.UserID)
	if err != nil || current.State != "past_due" || current.PendingCatalog != nil || current.PlanChangeBlocked != "past_due" {
		t.Fatalf("purchase after an invalid confirmation %+v %v", current, err)
	}
}

// TestNativePaymentsPlanChangeOffKeepsRenewals keeps today's behaviour without the
// plan change flag: a lifecycle observation confirming a downgrade schedules
// nothing, a renewal at another price is a profile mismatch, and a renewal at the
// purchased price grants the purchased plan.
func TestNativePaymentsPlanChangeOffKeepsRenewals(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	ends := time.Now().UTC().Truncate(time.Microsecond).Add(10 * 24 * time.Hour)
	f.activateUntil(t, ends)
	confirmed := f.bindingChange("next_renewal", plans.lite.Offer, plans.basic.Offer, ends, true)
	if receipt := f.receive(t, f.planLifecycle(t, 1, plans.lite.Offer, confirmed)); receipt.Disposition != "observed" {
		t.Fatalf("lifecycle without plan changes %+v", receipt)
	}
	if current, err := f.store.Current(f.ctx, f.purchase.UserID); err != nil || current.PendingCatalog != nil {
		t.Fatalf("lifecycle without plan changes scheduled a plan: %+v %v", current, err)
	}
	f.receiveHeld(t, f.renewalAt(t, 1, 1, plans.basic, ends), "paid_profile_mismatch")
	if receipt := f.receive(t, f.renewalAt(t, 2, 1, plans.lite, ends)); receipt.Disposition != "applied" {
		t.Fatalf("renewal at the purchased price %+v", receipt)
	}
	if grant := f.grantFrom(t, ends); grant.limit != "10.00000000" || grant.plan != plans.lite.PlanID {
		t.Fatalf("renewed grant %+v", grant)
	}
}

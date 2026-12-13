package payment

import (
	"encoding/json"
	"slices"
	"time"
)

// native_plan_schedule.go turns the SDK's confirmation of a renewal-time plan
// change into the pending plan of a recurring purchase, and picks the plan a
// renewal fact pays for. A downgrade, or the change back to the plan paid for now
// that cancels one, only replaces the Paddle price without billing; Paddle charges
// the new price at the next renewal, and the current grant keeps the plan that was
// paid for. A host answer that Paddle accepted such a change proves nothing about
// the price Paddle holds afterwards, so GetTok schedules nothing from it. The
// subscription binding the SDK publishes with every lifecycle observation lists
// its plan changes, and an entry is confirmed once the SDK observes the
// subscription at its target price; only that confirmation moves the pending plan.
//
// The renewal is the other half. A renewal that starts where the pending plan takes
// effect and bills the pending offer grants that plan and makes it the plan paid
// for now. Any other price stays held, because granting a plan at it could give the
// payer a period that was not charged for. When the price is the target of a
// stored request, the evidence that explains it may simply arrive later, so native
// storage revisits that renewal once later evidence of the purchase is applied.

// NativePlanSchedule is a renewal-time plan change the SDK confirmed on a purchase's
// binding: Paddle holds the target price from now on and bills it at the renewal at
// EffectiveAt, the end of the paid period the change was asked in. Cancel is true
// when the target is the plan paid for now, so no downgrade is pending any more;
// otherwise RequestKey names the change_plan request whose stored target snapshot
// becomes the pending plan. A cancel's RequestKey names the request that asked for
// it, or is empty when no stored request did.
type NativePlanSchedule struct {
	Cancel      bool      // target is the plan paid for now
	RequestKey  string    // stored management key of the confirmed request
	EffectiveAt time.Time // renewal at which the target plan starts
}

// nativeBindingPlanChange holds the fields GetTok reads from one entry of the SDK
// binding's planChanges history (BindingPlanChange in Payments SDK 0.8).
type nativeBindingPlanChange struct {
	Billing          string             `json:"billing"`                    // prorated_now or next_renewal
	TargetOffer      NativeOffer        `json:"targetOffer"`                // plan the change moves to
	SubscriptionRef  string             `json:"providerSubscriptionRef"`    // stream the change was made on
	Period           NativePaidInterval `json:"period"`                     // paid period the change was asked in
	ConfirmedVersion string             `json:"confirmedVersion,omitempty"` // first subscription version with the target price
}

// ScheduleNativePlanChange returns what a subscription lifecycle message means for
// the purchase's pending plan, or nil when it changes nothing. Call it only after
// ValidateNativeLifecycle accepted the message for the purchase and only while plan
// changes are on. recorded are the purchase's change_plan requests that were not
// refused, oldest first.
//
// The SDK confirms only the latest change of a binding, so the price Paddle holds is
// the target of the last confirmed entry. Only a next_renewal entry schedules
// anything; a confirmed upgrade is granted by its charge instead. The schedule
// cancels the pending plan when that target is the plan paid for now, and otherwise
// names the latest recorded request for exactly that offer that was not billed now.
// A target no request names returns nil, so Paddle's unexplained price surfaces as a
// held renewal rather than as a plan nobody asked for.
//
// A malformed confirmed entry, an unknown billing, or one made on another stream is
// ErrNativeEvidenceHeld. Whether the change belongs to the current paid period is
// left to storage, which knows where that period ends.
func ScheduleNativePlanChange(message *NativeEvidenceEnvelope, purchase NativePurchase, recorded []NativePlanChangeRequest) (*NativePlanSchedule, error) {
	var binding struct {
		PlanChanges []nativeBindingPlanChange `json:"planChanges"` // binding plan change history, oldest first
	}
	if message == nil || json.Unmarshal(message.Binding, &binding) != nil {
		return nil, ErrNativeEvidenceHeld
	}
	var change *nativeBindingPlanChange
	for i := range binding.PlanChanges {
		if binding.PlanChanges[i].ConfirmedVersion != "" {
			change = &binding.PlanChanges[i]
		}
	}
	if change == nil || change.Billing == "prorated_now" {
		return nil, nil
	}
	end, err := time.Parse(time.RFC3339Nano, change.Period.EndsAt)
	if change.Billing != "next_renewal" || change.SubscriptionRef != message.Aggregate.ID || err != nil || end.Nanosecond()%1000 != 0 {
		return nil, ErrNativeEvidenceHeld
	}
	schedule := &NativePlanSchedule{Cancel: sameNativeOffer(change.TargetOffer, purchase.PaidPlan().Offer), EffectiveAt: end.UTC()}
	for _, request := range slices.Backward(recorded) {
		if request.Billing != "prorated_now" && sameNativeOffer(request.Target.Offer, change.TargetOffer) {
			schedule.RequestKey = request.RequestKey
			return schedule, nil
		}
	}
	if schedule.Cancel {
		return schedule, nil
	}
	return nil, nil
}

// NativeRenewalPlan returns the catalog plan a renewal fact of a monthly purchase
// must pay for, whether that is the pending plan, and a held reason when the fact
// can pay for neither. Call it only while plan changes are on and only for a fact
// whose transaction has not paid a cycle yet; storage checks a later revision
// against the plan its cycle kept. recorded are the purchase's change_plan
// requests that were not refused.
//
// A pending downgrade takes effect at PendingEffectiveAt, so a renewal starting
// exactly there must bill the pending offer, and switches is true. A renewal at the
// plan paid for now from that point on is plan_change_pending_mismatch, because
// Paddle was confirmed to hold the pending price; an earlier one keeps the paid
// plan. A renewal at the pending offer that starts before PendingEffectiveAt is
// plan_change_period_mismatch: no later evidence moves that boundary, so it stays
// held for an operator instead of being replayed after every receipt. One that
// starts later waits like any requested price, for the renewal at the boundary to
// make the pending plan the plan paid for now.
// Another offer that a recorded request targets is plan_change_unconfirmed:
// the evidence that makes it the plan paid for now or the pending plan, an upgrade
// charge or a lifecycle confirmation, has not been applied yet. Any other offer is
// plan_change_unrecorded_price. Other classifications and a fact without one
// readable period start get the plan paid for now and no reason, so the cycle
// validator holds them by its own rules.
func NativeRenewalPlan(p NativePurchase, fact *NativeCompletion, recorded []NativePlanChangeRequest) (NativeCatalogOffer, bool, string) {
	paid := p.PaidPlan()
	if fact == nil || fact.Classification != "renewal" || len(fact.Lines) != 1 || fact.Lines[0].Period == nil {
		return paid, false, ""
	}
	start, err := time.Parse(time.RFC3339Nano, fact.Lines[0].Period.StartsAt)
	if err != nil {
		return paid, false, ""
	}
	pending, effective := p.PendingCatalog, p.PendingEffectiveAt
	scheduled := pending != nil && effective != nil
	switch {
	case scheduled && sameNativeOffer(fact.Offer, pending.Offer) && start.Equal(*effective):
		return *pending, true, ""
	case scheduled && sameNativeOffer(fact.Offer, pending.Offer) && start.Before(*effective):
		return paid, false, "plan_change_period_mismatch"
	case sameNativeOffer(fact.Offer, paid.Offer) && scheduled && !start.Before(*effective):
		return paid, false, "plan_change_pending_mismatch"
	case sameNativeOffer(fact.Offer, paid.Offer):
		return paid, false, ""
	}
	for _, request := range recorded {
		if sameNativeOffer(fact.Offer, request.Target.Offer) {
			return paid, false, "plan_change_unconfirmed"
		}
	}
	return paid, false, "plan_change_unrecorded_price"
}

package payment

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// native_plan_schedule_test.go pins which plan change history of an SDK binding
// schedules a pending plan, and which plan a renewal fact pays for while one is
// pending. Both decide what a renewal grants, so no wrong history may pass.

// scheduleOffer returns a ranked monthly offer whose price reference is its ID.
func scheduleOffer(id string, rank int64) NativeOffer {
	return NativeOffer{
		ApplicationID: "app", OfferID: id, Version: "1", PolicyVersion: "p", Profile: "monthly", Currency: "USD", PlanRank: &rank,
		Lines: []NativeOfferLine{{ProviderPriceRef: "pri_" + id, BenefitSlotID: "native_allowance", Quantity: 1}},
	}
}

// TestScheduleNativePlanChangeReadsTheLastConfirmedChange schedules only from the
// last confirmed renewal-time entry with a stored request for its exact target. A
// later unconfirmed entry keeps it, a confirmed change back to the paid plan cancels,
// and a confirmed entry on another stream or with an unreadable end holds.
func TestScheduleNativePlanChangeReadsTheLastConfirmedChange(t *testing.T) {
	lite, basic, std, maxOffer := scheduleOffer("lite", 10), scheduleOffer("basic", 5), scheduleOffer("std", 20), scheduleOffer("max", 30)
	purchase := NativePurchase{Catalog: NativeCatalogOffer{Offer: lite}}
	recorded := []NativePlanChangeRequest{
		{RequestKey: "k-basic", Target: NativeCatalogOffer{Offer: basic}, Billing: "next_renewal"},
		{RequestKey: "k-std", Target: NativeCatalogOffer{Offer: std}, Billing: "prorated_now"},
		{RequestKey: "k-lite", Target: NativeCatalogOffer{Offer: lite}},
	}
	ends := time.Date(2026, 12, 1, 0, 0, 0, 123456000, time.UTC)
	entry := func(billing string, target NativeOffer, confirmed bool) map[string]any {
		change := map[string]any{
			"billing": billing, "targetOffer": target, "providerSubscriptionRef": "sub_1",
			"period": map[string]string{"startsAt": "2026-11-01T00:00:00.123456Z", "endsAt": ends.Format(time.RFC3339Nano)},
		}
		if confirmed {
			change["confirmedVersion"] = "2026-11-20T00:00:00Z"
		}
		return change
	}
	cases := map[string]struct {
		changes []map[string]any
		want    *NativePlanSchedule
		held    bool
	}{
		"confirmed downgrade":    {changes: []map[string]any{entry("next_renewal", basic, true)}, want: &NativePlanSchedule{RequestKey: "k-basic", EffectiveAt: ends}},
		"later unconfirmed":      {changes: []map[string]any{entry("next_renewal", basic, true), entry("next_renewal", lite, false)}, want: &NativePlanSchedule{RequestKey: "k-basic", EffectiveAt: ends}},
		"confirmed cancel":       {changes: []map[string]any{entry("next_renewal", basic, true), entry("next_renewal", lite, true)}, want: &NativePlanSchedule{Cancel: true, RequestKey: "k-lite", EffectiveAt: ends}},
		"unconfirmed downgrade":  {changes: []map[string]any{entry("next_renewal", basic, false)}},
		"confirmed upgrade last": {changes: []map[string]any{entry("next_renewal", basic, true), entry("prorated_now", std, true)}},
		"unrequested target":     {changes: []map[string]any{entry("next_renewal", maxOffer, true)}},
		"upgrade request only":   {changes: []map[string]any{entry("next_renewal", std, true)}},
		"other stream": {changes: []map[string]any{func() map[string]any {
			c := entry("next_renewal", basic, true)
			c["providerSubscriptionRef"] = "sub_2"
			return c
		}()}, held: true},
		"unknown billing": {changes: []map[string]any{entry("later", basic, true)}, held: true},
		"nanosecond end": {changes: []map[string]any{func() map[string]any {
			c := entry("next_renewal", basic, true)
			c["period"] = map[string]string{"startsAt": "2026-11-01T00:00:00Z", "endsAt": "2026-12-01T00:00:00.1234567Z"}
			return c
		}()}, held: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			binding, err := json.Marshal(map[string]any{"planChanges": c.changes})
			if err != nil {
				t.Fatal(err)
			}
			message := &NativeEvidenceEnvelope{Binding: binding}
			message.Aggregate.ID = "sub_1"
			got, err := ScheduleNativePlanChange(message, purchase, recorded)
			if c.held {
				if !errors.Is(err, ErrNativeEvidenceHeld) {
					t.Fatalf("held entry gave %+v %v", got, err)
				}
				return
			}
			if err != nil || (got == nil) != (c.want == nil) || (got != nil && (got.Cancel != c.want.Cancel || got.RequestKey != c.want.RequestKey || !got.EffectiveAt.Equal(c.want.EffectiveAt))) {
				t.Fatalf("schedule %+v %v, want %+v", got, err, c.want)
			}
		})
	}
}

// TestNativeRenewalPlanFollowsThePendingPlan grants the pending plan only to the
// renewal that starts where it takes effect and bills its offer, holds that
// renewal at the old price, and names why any other price stays held: a pending
// plan billed before it takes effect for good, a later one until it does.
func TestNativeRenewalPlanFollowsThePendingPlan(t *testing.T) {
	lite, basic, std := scheduleOffer("lite", 10), scheduleOffer("basic", 5), scheduleOffer("std", 20)
	effective := time.Date(2026, 12, 1, 0, 0, 0, 123456000, time.UTC)
	purchase := NativePurchase{Catalog: NativeCatalogOffer{Offer: lite}, PendingCatalog: &NativeCatalogOffer{Offer: basic}, PendingEffectiveAt: &effective}
	recorded := []NativePlanChangeRequest{{RequestKey: "k-basic", Target: NativeCatalogOffer{Offer: basic}}, {RequestKey: "k-std", Target: NativeCatalogOffer{Offer: std}}}
	fact := func(offer NativeOffer, starts time.Time) *NativeCompletion {
		return &NativeCompletion{Classification: "renewal", Offer: offer, Lines: []NativeCompletionLine{{Period: &NativePaidInterval{StartsAt: starts.Format(time.RFC3339Nano)}}}}
	}
	cases := map[string]struct {
		fact     *NativeCompletion
		offer    string
		switches bool
		reason   string
	}{
		"pending plan at its start":   {fact(basic, effective), "basic", true, ""},
		"paid plan at the start":      {fact(lite, effective), "lite", false, "plan_change_pending_mismatch"},
		"paid plan before the start":  {fact(lite, effective.AddDate(0, -1, 0)), "lite", false, ""},
		"pending plan at another one": {fact(basic, effective.AddDate(0, 1, 0)), "lite", false, "plan_change_unconfirmed"},
		"pending plan before it":      {fact(basic, effective.AddDate(0, 0, -1)), "lite", false, "plan_change_period_mismatch"},
		"requested upgrade price":     {fact(std, effective), "lite", false, "plan_change_unconfirmed"},
		"unrequested price":           {fact(scheduleOffer("max", 30), effective), "lite", false, "plan_change_unrecorded_price"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			plan, switches, reason := NativeRenewalPlan(purchase, c.fact, recorded)
			if plan.Offer.OfferID != c.offer || switches != c.switches || reason != c.reason {
				t.Fatalf("renewal plan %s switches %v reason %q", plan.Offer.OfferID, switches, reason)
			}
		})
	}
}

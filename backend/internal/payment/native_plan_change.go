package payment

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// native_plan_change.go admits a recurring payer's request to move to another
// monthly plan in the middle of a paid period. It checks the request against the
// plan paid for now and Paddle's own limits, stores the request with the target's
// catalog snapshot before the payment host is called, and keeps the host's
// outcome. The host chooses the billing from the catalog plan ranks: a higher rank
// is an upgrade charged now (prorated_now), any other change waits for the next
// renewal (next_renewal), which also cancels a scheduled downgrade.
//
// Nothing here changes a grant or the pending plan. An upgrade raises the current
// grant only when its verified charge arrives as payment evidence, and a downgrade
// is scheduled only when the subscription evidence shows Paddle holding its price,
// then takes effect at the renewal it waits for. The stored request is what lets
// that evidence prove the change was asked for here: its key is stable, a repeat
// returns the stored outcome, a final one without calling the host again, and the
// same key with another target is a conflict. Refusals found before dispatch store
// nothing, so the payer can try again once the reason goes away.

const (
	// nativePlanChangeCutoff is how close to the renewal Paddle refuses item
	// changes: "You can't make changes to a subscription if the next billing
	// period is within 30 minutes". GetTok refuses at the same distance.
	nativePlanChangeCutoff = 30 * time.Minute
	// NativePlanChangeConfirmWindow bounds how long a change that no evidence has
	// confirmed yet blocks new changes (change_pending), how long after it was stored
	// a request may still be sent to the host again, and how long native storage
	// lets a proration credit wait for the upgrade charge that explains it. With
	// on_payment_failure prevent_change, Paddle collects an upgrade's prorated charge
	// while it applies the change and applies nothing when that payment fails, and a
	// renewal-time change replaces the price at once, so both notifications already
	// exist when the host answers. Paddle retries a live notification "up to 60
	// attempts in total over about two days"; the third day covers the payment
	// host's own delivery. After it the payer may ask again, and the SDK refuses a
	// change from a price Paddle no longer holds.
	NativePlanChangeConfirmWindow = 72 * time.Hour
	// NativePlanChangeDispatchLimit is how many times one stored request is sent to
	// the host, the first call included. Each retry only replays the operation the
	// SDK stored under the key, so a few cover any run of lost responses.
	NativePlanChangeDispatchLimit = 8
)

// NativePlanChange is one plan change outcome in the browser contract's terms.
// State is succeeded, pending, rejected or unknown. Billing is prorated_now or
// next_renewal and is set only for succeeded. Reason is set only for rejected:
// renewal_too_close, past_due, change_pending, downgrade_pending, same_plan,
// catalog_mismatch, conflict or unavailable. A host adapter fills the raw SDK
// result kind and code into State and Reason; the service maps them before
// anything is stored.
type NativePlanChange struct {
	State   string `json:"state"`             // outcome state
	Billing string `json:"billing,omitempty"` // host-chosen billing
	Reason  string `json:"reason,omitempty"`  // refusal reason
}

// NativePlanChangeRequest is one stored change_plan management request.
type NativePlanChangeRequest struct {
	RequestKey string             // stored key, native_manage:<payer>:<browser key>
	Target     NativeCatalogOffer // target snapshot taken before dispatch
	State      string             // succeeded, pending, rejected or unknown
	Billing    string             // host-chosen billing once succeeded
	Reason     string             // refusal reason once rejected
}

// ChangePlan moves the payer's current monthly purchase to another catalog plan.
// It returns ErrNativePaymentsDisabled while no scope has plan changes open,
// ErrNativePurchaseConflict for a malformed key or a purchase without a recurring
// binding, and otherwise an outcome: refusals found here are rejected outcomes
// with a contract reason, not errors.
//
// A new key is checked against the plan paid for now (PaidPlan), the purchase
// state, the 30 minute renewal cutoff, an earlier change still waiting for its
// evidence and a pending downgrade, then stored with the target snapshot before
// the host is called, so a lost response stays recoverable under the same key. A
// known key skips those checks and returns its stored outcome; only a pending or
// unknown one asks the host again, which replays the original operation instead
// of dispatching another. Every host call is counted on the request first
// (DispatchPlanChange), so one request reaches the host at most
// NativePlanChangeDispatchLimit times and only within NativePlanChangeConfirmWindow
// of being stored, and a known key is not sent again once the purchase can no
// longer change plans (unavailable: canceled, held or without a paid period); each
// of those answers the stored outcome. A transport failure is stored as unknown, never as a
// refusal, and so is an answer to a known key that does not come from that
// operation (nativePlanChangeUndetermined): an earlier call may have dispatched
// it, and a refusal would stop its charge from being granted. The answer is always
// the outcome stored for the key, which evidence may have made final first, so it
// matches what Current reports for that key.
func (s *NativeRecurring) ChangePlan(ctx context.Context, userID int64, offerID, requestKey string) (NativePlanChange, error) {
	if !s.PlanChangesEnabled() {
		return NativePlanChange{}, ErrNativePaymentsDisabled
	}
	if userID <= 0 || !nativeRequestKey(requestKey) {
		return NativePlanChange{}, ErrNativePurchaseConflict
	}
	purchase, err := s.store.Current(ctx, userID)
	if err != nil {
		return NativePlanChange{}, err
	}
	route, configured := s.routes[purchase.Scope]
	if !configured || purchase.Catalog.Offer.Profile != "monthly" || purchase.SDKBindingID == "" {
		return NativePlanChange{}, ErrNativePurchaseConflict
	}
	if !s.planChangesOpen(purchase.Scope) {
		return NativePlanChange{}, ErrNativePaymentsDisabled
	}
	request, err := route.Store.FindPlanChange(ctx, *purchase, requestKey)
	// A request an earlier call stored was handed to the host then, or meant to be.
	known := err == nil
	if errors.Is(err, ErrNativePurchaseNotFound) {
		target, refusal := s.planChangeTarget(purchase, offerID, time.Now())
		if refusal != "" {
			return NativePlanChange{State: "rejected", Reason: refusal}, nil
		}
		request, err = route.Store.SavePlanChange(ctx, *purchase, requestKey, target)
	}
	if errors.Is(err, ErrNativePurchaseConflict) {
		return NativePlanChange{State: "rejected", Reason: "conflict"}, nil
	}
	if err != nil {
		return NativePlanChange{}, err
	}
	if request.Target.Offer.OfferID != offerID {
		return NativePlanChange{State: "rejected", Reason: "conflict"}, nil
	}
	if request.State == "succeeded" || request.State == "rejected" {
		return NativePlanChange{State: request.State, Billing: request.Billing, Reason: request.Reason}, nil
	}
	dispatch := !known || nativePlanChangeBlocked(purchase, time.Now()) != "unavailable"
	if dispatch {
		if dispatch, err = route.Store.DispatchPlanChange(ctx, *purchase, request.RequestKey, NativePlanChangeDispatchLimit, NativePlanChangeConfirmWindow); err != nil {
			return NativePlanChange{}, err
		}
	}
	if !dispatch {
		// Re-read the request, which evidence may have made final meanwhile.
		if request, err = route.Store.FindPlanChange(ctx, *purchase, requestKey); err != nil {
			return NativePlanChange{}, err
		}
		return NativePlanChange{State: request.State, Billing: request.Billing, Reason: request.Reason}, nil
	}
	outcome, callErr := route.Host.ChangePlan(ctx, *purchase, request.RequestKey, offerID)
	if callErr != nil || (known && nativePlanChangeUndetermined(outcome)) {
		// The host may have dispatched before the failure, so the request stays
		// open under its key; the payer's retry replays it instead of a refusal.
		outcome = NativePlanChange{State: "unknown"}
	}
	return route.Store.SavePlanChangeResult(ctx, *purchase, request.RequestKey, nativePlanChangeOutcome(outcome))
}

// planChangesOpen reports whether the scope admits new plan changes: its
// connection has both the plan change flag and new collection enabled, and a host.
func (s *NativeRecurring) planChangesOpen(scope NativePaymentScope) bool {
	route, configured := s.routes[scope]
	return configured && route.PlanChanges && route.Enabled && route.Host != nil
}

// planChangeTarget returns the catalog target of a new plan change request, or
// the contract reason that refuses it before anything is stored.
//
// The purchase must be active, its paid period must end more than 30 minutes
// from now, and no earlier change may still wait for the evidence that confirms
// it (change_pending); nativePlanChangeBlocked gives the same reasons to the
// browser view. Target and paid plan both need a rank, read like the payment host
// does: the current catalog entry of the paid plan's offer, else its snapshot.
// The paid plan itself is a valid target only while a downgrade is pending,
// because that request cancels the downgrade; the pending plan is never a target
// again, and an upgrade waits until a pending downgrade is canceled, since Paddle
// already holds the lower price and would prorate from it.
func (s *NativeRecurring) planChangeTarget(p *NativePurchase, offerID string, now time.Time) (NativeCatalogOffer, string) {
	if blocked := nativePlanChangeBlocked(p, now); blocked != "" && blocked != "downgrade_pending" {
		return NativeCatalogOffer{}, blocked
	}
	target, ok := s.catalog[offerID]
	paid := p.PaidPlan()
	if !ok || s.offers[offerID] != p.Scope || target.Offer.Profile != "monthly" {
		return NativeCatalogOffer{}, "catalog_mismatch"
	}
	paidRank, targetRank := s.planRank(paid.Offer), target.Offer.PlanRank
	if paidRank == nil || targetRank == nil {
		return NativeCatalogOffer{}, "catalog_mismatch"
	}
	pending := p.PendingCatalog
	switch {
	case offerID == paid.Offer.OfferID && pending == nil:
		return NativeCatalogOffer{}, "same_plan"
	case pending != nil && offerID == pending.Offer.OfferID:
		return NativeCatalogOffer{}, "same_plan"
	case pending != nil && *targetRank > *paidRank:
		return NativeCatalogOffer{}, "downgrade_pending"
	}
	return target, ""
}

// planRank returns the rank of a plan the way the payment host reads it: from the
// current catalog entry with the same offer ID, else from the offer snapshot.
func (s *NativeRecurring) planRank(offer NativeOffer) *int64 {
	if current, ok := s.catalog[offer.OfferID]; ok {
		return current.Offer.PlanRank
	}
	return offer.PlanRank
}

// nativePlanChangeBlocked names why a monthly purchase cannot change plans now,
// or returns "". Paddle refuses item changes while payment is past due and in the
// last 30 minutes before the renewal. Any other purchase that is not active with
// a paid period, such as one canceled or held, is unavailable.
//
// change_pending blocks every new change while an earlier one that was not refused
// waits for the evidence that confirms it: the granted charge of an upgrade, or
// the subscription showing the price of a renewal-time change. Until then the plan
// paid for now and the pending plan still look unchanged, so a second change
// would start from a plan Paddle no longer holds and its evidence could not match.
// An uncertain request is retried under its own key, which this block never
// refuses; NativePlanChangeConfirmWindow ends the block for a confirmation that
// never arrives. A pending downgrade blocks upgrades only, which the caller
// applies to the requested direction.
func nativePlanChangeBlocked(p *NativePurchase, now time.Time) string {
	switch {
	case p.Catalog.Offer.Profile != "monthly":
		return ""
	case p.State == "past_due":
		return "past_due"
	case p.State != "active" || p.PaidUntil == nil:
		return "unavailable"
	case !p.PaidUntil.After(now.Add(nativePlanChangeCutoff)):
		return "renewal_too_close"
	case p.PlanChangeAwaitingAt != nil && now.Before(p.PlanChangeAwaitingAt.Add(NativePlanChangeConfirmWindow)):
		return "change_pending"
	case p.PendingCatalog != nil:
		return "downgrade_pending"
	}
	return ""
}

// nativePlanChangeOutcome maps a raw host result to the browser contract before
// it is stored. Pending and deferred work is pending; an unsupported capability
// is a rejection; anything else unrecognized, including a success without a
// known billing, stays unknown so the payer retries the same key. Only conflict
// and catalog_mismatch keep their own refusal reason, other codes are unavailable.
func nativePlanChangeOutcome(raw NativePlanChange) NativePlanChange {
	switch raw.State {
	case "succeeded":
		if raw.Billing == "prorated_now" || raw.Billing == "next_renewal" {
			return NativePlanChange{State: "succeeded", Billing: raw.Billing}
		}
	case "pending", "deferred":
		return NativePlanChange{State: "pending"}
	case "rejected", "unsupported":
		if raw.State == "rejected" && (raw.Reason == "conflict" || raw.Reason == "catalog_mismatch") {
			return NativePlanChange{State: "rejected", Reason: raw.Reason}
		}
		return NativePlanChange{State: "rejected", Reason: "unavailable"}
	}
	return NativePlanChange{State: "unknown"}
}

// nativePlanChangeUndetermined reports whether a raw host answer says nothing
// about an operation that an earlier call may have dispatched. unsupported comes
// from a host or provider without plan changes before the SDK looks the key up,
// for example after the host's switch was turned off, and the SDK's unavailable
// is a refusal only for a key it has not stored. Either one is final for a new
// key, but for a known key the request must stay open: its charge may already be
// collected, and only a request that was not refused lets that charge be granted.
func nativePlanChangeUndetermined(raw NativePlanChange) bool {
	return raw.State == "unsupported" || (raw.State == "rejected" && raw.Reason == "unavailable")
}

// nativeRequestKey reports whether a browser request key is 16 to 128 bytes
// without spaces or control characters, the rule every native request key follows.
func nativeRequestKey(key string) bool {
	return len(key) >= 16 && len(key) <= 128 && !strings.ContainsFunc(key, func(r rune) bool { return r <= 32 || r == 127 })
}

// NativeManagementKey returns the stored management key of a payer's browser key.
// The payer prefix keeps two payers' identical browser keys apart in the store.
func NativeManagementKey(userID int64, requestKey string) string {
	return "native_manage:" + strconv.FormatInt(userID, 10) + ":" + requestKey
}

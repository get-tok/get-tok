package payment

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"
)

// native_lifecycle.go validates the public SDK's recurring observations against
// the original native purchase. Status and scheduled cancellation describe future
// collection; they never prove payment or provide quota boundaries. Exact provider
// version timestamps let native storage reject delayed lifecycle regression. The
// plan changes the binding carries are read separately, by ScheduleNativePlanChange.

// NativeLifecycle retains a validated observation without granting any paid allowance.
type NativeLifecycle struct {
	State           string     // Observed native recurring state.
	Version         string     // Original provider version timestamp.
	IntentID        string     // Original SDK purchase identity.
	BindingID       string     // Original SDK recurring binding.
	SubscriptionRef string     // Selected provider recurring stream.
	Cancellation    *time.Time // Optional future collection cutoff.
}

// nativeKnown preserves the SDK's known-versus-unknown observation field semantics.
type nativeKnown[T any] struct {
	Presence string `json:"presence"` // Known or unknown field presence.
	Value    T      `json:"value"`    // Provider value when known.
}

// nativeLifecycleBinding contains public fields needed to enforce original recurring ownership.
type nativeLifecycleBinding struct {
	BindingID string      `json:"bindingId"`                // Original SDK recurring binding.
	BuyerID   string      `json:"buyerId"`                  // Authorized native payer identity.
	IntentID  string      `json:"originatingIntentId"`      // Original SDK purchase intent.
	Offer     NativeOffer `json:"offer"`                    // Offer the binding follows now.
	Refs      []string    `json:"providerSubscriptionRefs"` // Independently observed provider streams.
	Selected  string      `json:"selectedSubscriptionRef"`  // Optional selected recurring stream.
}

// nativeScheduledCancellation describes a collection change without changing paid grants.
type nativeScheduledCancellation struct {
	Action      string `json:"action"`      // Supported future cancellation action.
	EffectiveAt string `json:"effectiveAt"` // Exact observed collection cutoff.
}

// nativeSubscriptionObservation retains typed lifecycle fields and verified source provenance.
type nativeSubscriptionObservation struct {
	Kind      string                                    `json:"kind"`            // Public subscription observation discriminator.
	Ref       string                                    `json:"subscriptionRef"` // Original provider recurring stream.
	Version   string                                    `json:"version"`         // Exact provider observation version.
	Status    nativeKnown[string]                       `json:"status"`          // Known provider lifecycle state.
	Scheduled nativeKnown[*nativeScheduledCancellation] `json:"scheduledChange"` // Known future change or null.
	Source    NativeEvidenceSource                      `json:"source"`          // Verified provider observation provenance.
}

// ValidateNativeLifecycle verifies original recurring ownership and supported provider status.
// The order supplies immutable offer and payer expectations. Unknown fields,
// multiple provider streams, another SDK identity or unqualified provenance remain
// held. Scheduled cancellation requires an exact PostgreSQL representable instant.
// Active, delinquent and canceled observations never change the paid interval,
// remaining allowance or usage of an existing native grant; storage owns the
// monotonic comparison against previously committed lifecycle evidence.
//
// The binding's offer must be the purchased offer, the plan paid for now, the
// confirmed pending plan or one of recorded, the targets of the purchase's
// change_plan requests that were not refused; any other offer is held. The SDK
// moves the binding to a confirmed upgrade's target at once, possibly before its
// charge is granted here, and to a downgrade's target once it observes a period
// that starts after the change, possibly before that renewal is granted here.
func ValidateNativeLifecycle(message *NativeEvidenceEnvelope, purchase NativePurchase, recorded ...NativeOffer) (NativeLifecycle, error) {
	var result NativeLifecycle
	if message == nil || message.Kind != "subscription_complete" || message.EnvelopeVersion != 1 || message.SchemaVersion != 1 || message.Aggregate.Type != "subscription" || message.Flags == nil || len(message.Flags) != 0 {
		return result, ErrNativeEvidenceHeld
	}
	var binding nativeLifecycleBinding
	var observation nativeSubscriptionObservation
	if json.Unmarshal(message.Binding, &binding) != nil || json.Unmarshal(message.Observation, &observation) != nil {
		return result, ErrNativeEvidenceHeld
	}
	if binding.BuyerID != strconv.FormatInt(purchase.UserID, 10) || binding.IntentID == "" || binding.BindingID == "" ||
		(purchase.SDKIntentID != "" && purchase.SDKIntentID != binding.IntentID) || (purchase.SDKBindingID != "" && purchase.SDKBindingID != binding.BindingID) ||
		!nativeBindingOffer(binding.Offer, purchase, recorded) || len(binding.Refs) != 1 || binding.Refs[0] != message.Aggregate.ID ||
		(binding.Selected != "" && binding.Selected != message.Aggregate.ID) || observation.Kind != "subscription" || observation.Ref != message.Aggregate.ID ||
		(purchase.ProviderSubscriptionRef != "" && purchase.ProviderSubscriptionRef != message.Aggregate.ID) || observation.Status.Presence != "known" ||
		observation.Scheduled.Presence != "known" || observation.Source.ReceiptID == "" || !nativeDigestPattern.MatchString(observation.Source.RepresentationDigest) ||
		observation.Source.DecoderVersion == "" || observation.Source.APIProfile == "" ||
		(observation.Source.Kind != "verified_webhook" && observation.Source.Kind != "authenticated_api") {
		return result, ErrNativeEvidenceHeld
	}
	if _, err := time.Parse(time.RFC3339Nano, observation.Version); err != nil {
		return result, ErrNativeEvidenceHeld
	}
	result = NativeLifecycle{State: observation.Status.Value, Version: observation.Version, IntentID: binding.IntentID, BindingID: binding.BindingID, SubscriptionRef: observation.Ref}
	if result.State != "active" && result.State != "past_due" && result.State != "canceled" {
		return NativeLifecycle{}, ErrNativeEvidenceHeld
	}
	if scheduled := observation.Scheduled.Value; scheduled != nil {
		if scheduled.Action != "cancel" {
			return NativeLifecycle{}, ErrNativeEvidenceHeld
		}
		at, err := time.Parse(time.RFC3339Nano, scheduled.EffectiveAt)
		if err != nil || at.Nanosecond()%1000 != 0 {
			return NativeLifecycle{}, ErrNativeEvidenceHeld
		}
		result.Cancellation = &at
		if result.State == "active" {
			result.State = "cancel_scheduled"
		}
	}
	return result, nil
}

// nativeBindingOffer reports whether a binding names the purchased offer, the plan
// paid for now, the pending plan or one of the recorded request targets.
func nativeBindingOffer(actual NativeOffer, p NativePurchase, recorded []NativeOffer) bool {
	accepted := append([]NativeOffer{p.Catalog.Offer, p.PaidPlan().Offer}, recorded...)
	if p.PendingCatalog != nil {
		accepted = append(accepted, p.PendingCatalog.Offer)
	}
	return slices.ContainsFunc(accepted, func(offer NativeOffer) bool { return sameNativeOffer(actual, offer) })
}

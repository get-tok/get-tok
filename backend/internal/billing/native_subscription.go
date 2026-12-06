package billing

import (
	"errors"
	"math"
	"strings"
	"time"
)

// native_subscription.go defines the immutable terms carried by externally paid
// native grants. A paid cycle owns one half-open allowance interval, regardless
// of whether its calendar month contains twenty-eight or thirty-one days. The
// usual monthly counter stores consumption of that whole interval, while daily
// and weekly counters remain simultaneous restrictions on the same allowance.
//
// Native paid terms also identify the restricted request profile whose admitted
// excess is covered by the operator. They are copied from the purchase before
// collection and never rebuilt from a subsequently edited plan. Storage enforces
// cycle uniqueness and admission custody; these values describe those decisions
// without performing provider, database, or clock operations themselves.

const (
	// NativeSubscriptionOnlyV1 identifies paid grants that never debit a customer's
	// wallet for uncovered completed usage; ordinary subscription policies retain
	// their existing semantics outside this explicitly selected profile.
	NativeSubscriptionOnlyV1 = "native_subscription_only_v1"
)

var (
	// ErrNativePaidGrantImmutable directs incompatible generic grant mutations to
	// the recurring lifecycle, preserving purchased periods and already consumed allowance.
	ErrNativePaidGrantImmutable = errors.New("externally paid grants require their recurring payment lifecycle")
	// ErrNativeAdmissionInvalid rejects completion without its original durable
	// admission instead of choosing another paid period or a wallet.
	ErrNativeAdmissionInvalid = errors.New("native subscription admission is missing or inconsistent")
)

// NativePaidTerms retains purchased limits and the bounded inference profile.
type NativePaidTerms struct {
	PlanName          string            `json:"planName"`          // purchased display name
	OfferID           string            `json:"offerId"`           // immutable catalog identity
	OfferVersion      string            `json:"offerVersion"`      // purchased catalog revision
	PolicyVersion     string            `json:"policyVersion"`     // purchased policy revision
	GroupIDs          []int64           `json:"groupIds"`          // permitted routing groups
	GroupRates        map[int64]float64 `json:"groupRates"`        // snapshotted group multipliers
	Models            []string          `json:"models"`            // admitted exact model identifiers
	MaxInputBytes     int               `json:"maxInputBytes"`     // UTF-8 request limit
	MaxOutputTokens   int               `json:"maxOutputTokens"`   // upstream output limit
	MaxAccepted       int               `json:"maxAccepted"`       // outstanding payer admission limit
	MaxRequestCostUSD float64           `json:"maxRequestCostUsd"` // USD exposure per admission
}

// NativeUsageAttribution identifies server-admitted work across key rotation and
// paid-period changes. The durable admission owns its original payer and grant;
// completion carries this identity through the existing retained command path.
type NativeUsageAttribution struct {
	AdmissionID string    `json:"admissionId"` // durable accepted operation
	CycleID     string    `json:"cycleId"`     // original paid cycle
	GrantID     int64     `json:"grantId"`     // original native grant
	AcceptedAt  time.Time `json:"acceptedAt"`  // authoritative admission instant
	Policy      string    `json:"policy"`      // original coverage policy
}

// NativeAdmissionRequest contains already authenticated, bounded request facts.
// The database checks these facts against current primary authority and purchased
// terms while locking the payer; callers cannot select a different paid cycle.
type NativeAdmissionRequest struct {
	UserID         int64  // authenticated native payer
	KeyID          int64  // managed recipient credential
	KeyCredential  string // presented secret bound to the primary credential row
	GrantID        int64  // prepared native subscription
	GroupID        int64  // exact selected routing group
	Model          string // admitted exact model
	InputBytes     int    // validated wire payload size
	OutputTokens   int    // enforced upstream output bound
	AuthorityEpoch string // externally retained restore epoch
	// CurrentAccountVersion delegates the existing identity fingerprint policy.
	// Admission calls it on current account fields while holding the payer lock.
	CurrentAccountVersion func(email, passwordHash string) int64
}

// IsExternallyPaid reports whether recurring payment evidence owns this grant.
// An unknown nonempty policy remains protected from generic edits, even when
// its profile cannot be admitted by this version of the application.
func (s *UserSubscription) IsExternallyPaid() bool {
	return s != nil && (s.NativePaidCycleID != nil || s.FundingPolicy != "")
}

// HasNativePaidPeriod reports the exact supported interval and funding policy.
// Callers still check ownership, effective status and remaining quota before
// admitting work; this predicate only validates the paid grant representation.
func (s *UserSubscription) HasNativePaidPeriod() bool {
	return s != nil && s.NativePaidCycleID != nil && *s.NativePaidCycleID != "" &&
		s.FundingPolicy == NativeSubscriptionOnlyV1 && s.ExpiresAt.After(s.StartsAt)
}

// Validate rejects incomplete or unbounded purchased inference terms before use.
// Its limits describe the single admitted request profile, while storage applies
// the shared payer admission bound across keys and concurrent server processes.
func (t NativePaidTerms) Validate() error {
	if t.PlanName == "" || t.OfferID == "" || t.OfferVersion == "" || t.PolicyVersion == "" ||
		len(t.GroupIDs) == 0 || len(t.Models) == 0 || t.MaxInputBytes <= 0 || t.MaxInputBytes > 8<<20 ||
		t.MaxOutputTokens <= 0 || t.MaxOutputTokens > 65536 || t.MaxAccepted <= 0 || t.MaxAccepted > 64 ||
		t.MaxRequestCostUSD <= 0 || math.IsNaN(t.MaxRequestCostUSD) || math.IsInf(t.MaxRequestCostUSD, 0) {
		return ErrNativeAdmissionInvalid
	}
	groups := make(map[int64]bool, len(t.GroupIDs))
	for _, id := range t.GroupIDs {
		if id <= 0 || groups[id] {
			return ErrNativeAdmissionInvalid
		}
		groups[id] = true
	}
	seen := make(map[string]bool, len(t.Models))
	for _, model := range t.Models {
		if model == "" || strings.TrimSpace(model) != model || seen[model] {
			return ErrNativeAdmissionInvalid
		}
		seen[model] = true
	}
	for group, rate := range t.GroupRates {
		if !groups[group] || rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
			return ErrNativeAdmissionInvalid
		}
	}
	return nil
}

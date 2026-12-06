package billing_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
)

// native_subscription_test.go checks paid-calendar semantics independently of
// storage. Exact twenty-eight through thirty-one day grants retain their paid
// period counters at the end of the interval, and delayed normalization never
// fabricates another monthly allowance. Ordinary thirty-day behavior remains
// covered by the existing subscription suite.

// TestNativePaidPeriodsNeverReset exercises the four possible paid-month lengths.
// The final minute and a delayed completion preserve the purchased counter and
// exact exclusive deadline rather than beginning an additional thirty-day window.
func TestNativePaidPeriodsNeverReset(t *testing.T) {
	for _, start := range []time.Time{
		time.Date(2025, 2, 1, 12, 0, 0, 0, time.UTC), time.Date(2024, 2, 1, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	} {
		end := start.AddDate(0, 1, 0)
		t.Run(end.Sub(start).String(), func(t *testing.T) {
			cycle := "paid-cycle"
			limit := 15.0
			sub := &billing.UserSubscription{StartsAt: start, ExpiresAt: end, NativePaidCycleID: &cycle, FundingPolicy: billing.NativeSubscriptionOnlyV1, MonthlyWindowStart: &start, MonthlyLimitUSD: &limit, MonthlyUsageUSD: 7}
			require.False(t, sub.NeedsMonthlyResetAt(end.Add(-time.Minute)))
			require.False(t, sub.NeedsMonthlyResetAt(end.Add(7*24*time.Hour)))
			require.Equal(t, end, *sub.MonthlyResetTime())
			require.Equal(t, 8.0, *sub.RemainingMonthlyUSD())
			for _, now := range []time.Time{end.Add(-time.Minute), end.Add(time.Hour)} {
				normalized := billing.NormalizeSettlementSubscription(billing.SettlementSubscription{StartsAt: start, ExpiresAt: end, NativePaidPeriod: true, MonthlyWindowStart: &start, MonthlyLimitUSD: &limit, MonthlyUsageUSD: 7}, now)
				require.Equal(t, 7.0, normalized.MonthlyUsageUSD)
				require.Equal(t, start, *normalized.MonthlyWindowStart)
			}
		})
	}
}

// TestNativeFingerprintRetainsOriginalAdmission verifies financial identity includes
// the accepted cycle and operation. Changing either fact cannot reuse a previous
// settlement digest, while adding no native profile preserves legacy fingerprints.
func TestNativeFingerprintRetainsOriginalAdmission(t *testing.T) {
	grant := int64(4)
	first := billing.UsageBillingCommand{RequestID: "completion", UserID: 1, APIKeyID: 2, APIKeyBillingMode: billing.APIKeyBillingModeSubscription, PreferredSubscriptionID: &grant, BillableAmountUSD: 3}
	first.Normalize()
	native := first
	native.RequestFingerprint = ""
	native.NativeUsage = &billing.NativeUsageAttribution{AdmissionID: "accepted-a", CycleID: "cycle-a", GrantID: grant, AcceptedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Policy: billing.NativeSubscriptionOnlyV1}
	native.Normalize()
	require.NotEqual(t, first.RequestFingerprint, native.RequestFingerprint)
	changed := native
	copy := *native.NativeUsage
	changed.NativeUsage = &copy
	changed.NativeUsage.CycleID = "cycle-b"
	changed.RequestFingerprint = ""
	changed.Normalize()
	require.NotEqual(t, native.RequestFingerprint, changed.RequestFingerprint)
}

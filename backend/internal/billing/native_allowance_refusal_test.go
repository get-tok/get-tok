package billing_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
)

// TestNativeAllowanceExhaustedResets checks the reset instants Desktop shows next
// to the Upgrade button. A weekly window that would refill after the paid
// period ends reports the period end instead, the original sentinel stays
// matchable, and grants or errors outside the native profile are not described.
func TestNativeAllowanceExhaustedResets(t *testing.T) {
	cycle := "paid-cycle"
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	weekly := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	limit := 16.0
	grant := &billing.UserSubscription{
		PlanID:            3,
		StartsAt:          start,
		ExpiresAt:         start.AddDate(0, 1, 0),
		WeeklyWindowStart: &weekly,
		WeeklyLimitUSD:    &limit,
		MonthlyLimitUSD:   &limit,
		NativePaidCycleID: &cycle,
		FundingPolicy:     billing.NativeSubscriptionOnlyV1,
		PaidTerms:         billing.NativePaidTerms{PlanName: "Standard", OfferID: "gettok-standard"},
	}
	calendar := timezone.NewCalendar(time.UTC)

	monthly := billing.NewNativeAllowanceExhausted(grant, billing.ErrMonthlyLimitExceeded, calendar)
	require.NotNil(t, monthly)
	require.Equal(t, billing.NativeAllowanceWindowMonthly, monthly.Window)
	require.Equal(t, grant.ExpiresAt, monthly.ResetsAt)
	require.Equal(t, "Standard", monthly.PlanName)
	require.ErrorIs(t, monthly, billing.ErrMonthlyLimitExceeded)
	require.True(t, billing.IsSubscriptionQuotaExceeded(monthly))

	capped := billing.NewNativeAllowanceExhausted(grant, billing.ErrWeeklyLimitExceeded, calendar)
	require.NotNil(t, capped)
	require.Equal(t, billing.NativeAllowanceWindowWeekly, capped.Window)
	require.Equal(t, grant.ExpiresAt, capped.ResetsAt, "a weekly refill after the paid period cannot be promised")

	require.Nil(t, billing.NewNativeAllowanceExhausted(&billing.UserSubscription{StartsAt: start, ExpiresAt: grant.ExpiresAt}, billing.ErrMonthlyLimitExceeded, calendar))
	require.Nil(t, billing.NewNativeAllowanceExhausted(grant, errors.New("other"), calendar))
}

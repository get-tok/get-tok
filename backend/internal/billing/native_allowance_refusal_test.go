package billing_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
)

// TestNativeAllowanceExhaustedNamesBindingWindow checks which window and refill
// a refusal reports when one or several windows are full. The paid-period
// allowance wins because it does not refill inside the period, the later of
// daily and weekly wins, a refill at the period end is reported as none, and
// grants or errors outside the native profile are not described.
func TestNativeAllowanceExhaustedNamesBindingWindow(t *testing.T) {
	cycle := "paid-cycle"
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	today := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	week := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	daily, weekly, period := 2.0, 8.0, 20.0
	calendar := timezone.NewCalendar(time.UTC)
	grant := func(dailyUsed, weeklyUsed, periodUsed float64, weekStart time.Time) *billing.UserSubscription {
		return &billing.UserSubscription{
			StartsAt:          start,
			ExpiresAt:         start.AddDate(0, 1, 0),
			DailyWindowStart:  &today,
			WeeklyWindowStart: &weekStart,
			DailyLimitUSD:     &daily,
			WeeklyLimitUSD:    &weekly,
			MonthlyLimitUSD:   &period,
			DailyUsageUSD:     dailyUsed,
			WeeklyUsageUSD:    weeklyUsed,
			MonthlyUsageUSD:   periodUsed,
			NativePaidCycleID: &cycle,
			FundingPolicy:     billing.NativeSubscriptionOnlyV1,
			PaidTerms:         billing.NativePaidTerms{PlanName: "Standard", OfferID: "gettok-standard"},
		}
	}

	only := billing.NewNativeAllowanceExhausted(grant(2.1, 3, 5, week), billing.ErrDailyLimitExceeded, calendar)
	require.Equal(t, billing.NativeAllowanceWindowDaily, only.Window)
	require.Equal(t, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), *only.ResetsAt)
	require.Equal(t, start.AddDate(0, 1, 0), only.PeriodEndsAt)
	require.Equal(t, "Standard", only.PlanName)
	require.ErrorIs(t, only, billing.ErrDailyLimitExceeded)

	// The precheck reports the daily sentinel first, but the payer stays blocked
	// until the period ends, so the paid period is the window to report.
	both := billing.NewNativeAllowanceExhausted(grant(2.1, 3, 20.1, week), billing.ErrDailyLimitExceeded, calendar)
	require.Equal(t, billing.NativeAllowanceWindowPaidPeriod, both.Window)
	require.Nil(t, both.ResetsAt)
	require.ErrorIs(t, both, billing.ErrMonthlyLimitExceeded)
	require.Equal(t, "monthly usage limit exceeded", apperror.Message(both))

	shorter := billing.NewNativeAllowanceExhausted(grant(2.1, 8, 5, week), billing.ErrDailyLimitExceeded, calendar)
	require.Equal(t, billing.NativeAllowanceWindowWeekly, shorter.Window)
	require.Equal(t, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), *shorter.ResetsAt)

	// A locked check can refuse the paid period while settled usage is still
	// below the ceiling; the window named by the refusal always counts.
	locked := billing.NewNativeAllowanceExhausted(grant(0, 0, 19, week), billing.ErrMonthlyLimitExceeded, calendar)
	require.Equal(t, billing.NativeAllowanceWindowPaidPeriod, locked.Window)

	lastWeek := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	final := billing.NewNativeAllowanceExhausted(grant(0, 8, 5, lastWeek), billing.ErrWeeklyLimitExceeded, calendar)
	require.Equal(t, billing.NativeAllowanceWindowWeekly, final.Window)
	require.Nil(t, final.ResetsAt, "a weekly refill after the paid period cannot be promised")

	// On the last partial day the weekly window refills before the period ends
	// but the daily one does not, so the daily window stays closed longest.
	lastDay := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	tail := grant(2.1, 8, 5, time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC))
	tail.DailyWindowStart = &lastDay
	closing := billing.NewNativeAllowanceExhausted(tail, billing.ErrWeeklyLimitExceeded, calendar)
	require.Equal(t, billing.NativeAllowanceWindowDaily, closing.Window)
	require.Nil(t, closing.ResetsAt)
	require.ErrorIs(t, closing, billing.ErrDailyLimitExceeded)

	require.Nil(t, billing.NewNativeAllowanceExhausted(&billing.UserSubscription{StartsAt: start, ExpiresAt: start.AddDate(0, 1, 0)}, billing.ErrMonthlyLimitExceeded, calendar))
	require.Nil(t, billing.NewNativeAllowanceExhausted(grant(2.1, 3, 5, week), errors.New("other"), calendar))
	require.Equal(t, "subscription usage limit exceeded", (&billing.NativeAllowanceExhausted{}).Error())
}

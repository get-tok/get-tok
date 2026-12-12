package billing

import (
	"errors"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
)

// native_allowance_refusal.go describes why a native paid grant refused new
// work and when that refusal ends. Desktop shows this description next to a
// link to the plan page, so it names the window that blocks the payer, the
// refill instant inside the paid period, the period end and the purchased plan.
//
// Several windows can be exhausted at once, and callers check them in
// different orders. The description therefore names the binding window: the
// exhausted one that stays closed longest. The paid-period allowance never
// refills inside its period, so it wins over daily and weekly limits; between
// those two the later refill wins. The description wraps the binding window's
// sentinel, so errors.Is classification keeps working.

// Native allowance window names identify the binding restriction in public
// refusals. They match the window names of the native status API.
const (
	NativeAllowanceWindowPaidPeriod = "paid_period" // whole paid-period allowance
	NativeAllowanceWindowWeekly     = "weekly"      // seven-day restriction
	NativeAllowanceWindowDaily      = "daily"       // calendar-day restriction
)

// NativeAllowanceExhausted reports the binding exhausted window of one native
// paid grant together with the facts a client needs to explain the refusal.
type NativeAllowanceExhausted struct {
	Window string // paid_period, weekly or daily
	// ResetsAt is the instant the window refills inside the current paid period.
	// It is nil when no refill happens before the period ends, because only a
	// renewal, which may not follow, can restore allowance after that.
	ResetsAt     *time.Time
	PeriodEndsAt time.Time // exclusive end of the current paid period
	PlanName     string    // purchased display name from paid terms
	// cause is the binding window's sentinel, so errors.Is and apperror
	// classification still recognize a daily, weekly or monthly refusal.
	cause error
}

// nativeAllowanceWindow pairs one restriction with its usage and refill instant.
type nativeAllowanceWindow struct {
	name     string     // public window name
	sentinel error      // quota error that refuses this window
	limit    *float64   // configured ceiling; nil or nonpositive is unlimited
	used     float64    // usage counted against the ceiling
	reset    *time.Time // next refill, or nil when it is unknown
}

// NewNativeAllowanceExhausted describes a quota refusal of a native paid grant.
// It returns nil when sub is not a native paid period or cause is not a daily,
// weekly or monthly quota refusal, so callers keep their generic response.
//
// sub must carry the usage and window anchors the refusing check observed.
// The window named by cause always counts as exhausted, even when the locked
// check also counted retained work that usage does not show yet. calendar is
// the accounting calendar that anchors daily windows.
func NewNativeAllowanceExhausted(sub *UserSubscription, cause error, calendar timezone.Calendar) *NativeAllowanceExhausted {
	if !sub.HasNativePaidPeriod() || !IsSubscriptionQuotaExceeded(cause) {
		return nil
	}
	windows := []nativeAllowanceWindow{
		{name: NativeAllowanceWindowPaidPeriod, sentinel: ErrMonthlyLimitExceeded, limit: sub.MonthlyLimitUSD, used: sub.MonthlyUsageUSD},
		{name: NativeAllowanceWindowWeekly, sentinel: ErrWeeklyLimitExceeded, limit: sub.WeeklyLimitUSD, used: sub.WeeklyUsageUSD, reset: sub.WeeklyResetTime()},
		{name: NativeAllowanceWindowDaily, sentinel: ErrDailyLimitExceeded, limit: sub.DailyLimitUSD, used: sub.DailyUsageUSD, reset: sub.DailyResetTime(calendar)},
	}
	var binding *NativeAllowanceExhausted
	for _, window := range windows {
		full := window.limit != nil && *window.limit > 0 && window.used >= *window.limit
		if !full && !errors.Is(cause, window.sentinel) {
			continue
		}
		// A refill at or after the period end, or an unknown one, is no refill
		// of this period; reporting it would promise allowance nobody issued.
		var reset *time.Time
		if window.reset != nil && window.reset.Before(sub.ExpiresAt) {
			at := *window.reset
			reset = &at
		}
		// Windows are listed broadest first, so a tie keeps the broader one.
		if binding == nil || refillsLater(reset, binding.ResetsAt) {
			binding = &NativeAllowanceExhausted{Window: window.name, ResetsAt: reset, cause: window.sentinel}
		}
	}
	if binding == nil {
		return nil
	}
	binding.PeriodEndsAt = sub.ExpiresAt
	binding.PlanName = sub.PaidTerms.PlanName
	return binding
}

// refillsLater reports whether refill a comes strictly after refill b. A nil
// refill never happens inside the period, so it is later than any instant.
func refillsLater(a, b *time.Time) bool {
	if b == nil {
		return false
	}
	return a == nil || a.After(*b)
}

// Error returns the binding window's quota sentinel text. apperror.Message
// extracts its public phrase, such as "monthly usage limit exceeded".
func (e *NativeAllowanceExhausted) Error() string {
	if e.cause == nil {
		return "subscription usage limit exceeded"
	}
	return e.cause.Error()
}

// Unwrap exposes the binding window's daily, weekly or monthly sentinel to errors.Is.
func (e *NativeAllowanceExhausted) Unwrap() error {
	return e.cause
}

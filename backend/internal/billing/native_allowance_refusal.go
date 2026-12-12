package billing

import (
	"errors"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
)

// native_allowance_refusal.go describes why a native paid grant refused new
// work and when that refusal ends. Desktop shows this description with an
// upgrade action, so it names the exhausted window, its reset instant, the paid
// period end and the purchased plan instead of only a generic quota message.
//
// The description wraps the existing daily, weekly and monthly sentinels, so
// callers that classify quota errors with errors.Is keep working. Reset instants
// reuse the grant's own window rules: a native paid period never resets its
// monthly counter before the period ends, and shorter windows stop at that end.

// Native allowance window names identify the exhausted restriction in public
// refusals. They are stable wire values that Desktop matches without parsing text.
const (
	NativeAllowanceWindowMonthly = "monthly" // whole paid-period allowance
	NativeAllowanceWindowDaily   = "daily"   // calendar-day restriction
	NativeAllowanceWindowWeekly  = "weekly"  // seven-day restriction
)

// NativeAllowanceExhausted reports a confirmed exhausted window of one native
// paid grant together with the facts a client needs to offer an upgrade.
type NativeAllowanceExhausted struct {
	Window       string    // monthly, daily or weekly
	ResetsAt     time.Time // instant the exhausted window refills
	PeriodEndsAt time.Time // exclusive end of the current paid period
	PlanID       int64     // issued source plan identifier
	PlanName     string    // purchased display name from paid terms
	OfferID      string    // purchased catalog offer identity
	// cause keeps the original sentinel so errors.Is and apperror classification
	// still recognize the daily, weekly or monthly quota refusal.
	cause error
}

// NewNativeAllowanceExhausted describes cause for a native paid grant. It returns
// nil when sub is not a native paid period or cause is not one of the daily,
// weekly or monthly quota sentinels, so callers keep their generic refusal.
//
// The calendar must be the accounting calendar that anchored the daily window;
// a missing window anchor falls back to the paid period end, which is the
// latest instant any native window can refill.
func NewNativeAllowanceExhausted(sub *UserSubscription, cause error, calendar timezone.Calendar) *NativeAllowanceExhausted {
	if !sub.HasNativePaidPeriod() {
		return nil
	}
	refusal := &NativeAllowanceExhausted{
		ResetsAt:     sub.ExpiresAt,
		PeriodEndsAt: sub.ExpiresAt,
		PlanID:       sub.PlanID,
		PlanName:     sub.PaidTerms.PlanName,
		OfferID:      sub.PaidTerms.OfferID,
		cause:        cause,
	}
	var reset *time.Time
	switch {
	case errors.Is(cause, ErrMonthlyLimitExceeded):
		refusal.Window = NativeAllowanceWindowMonthly
	case errors.Is(cause, ErrDailyLimitExceeded):
		refusal.Window = NativeAllowanceWindowDaily
		reset = sub.DailyResetTime(calendar)
	case errors.Is(cause, ErrWeeklyLimitExceeded):
		refusal.Window = NativeAllowanceWindowWeekly
		reset = sub.WeeklyResetTime()
	default:
		return nil
	}
	// Shorter windows cannot refill after the paid period ends; the later
	// instant would promise allowance that only a renewal can create.
	if reset != nil && reset.Before(sub.ExpiresAt) {
		refusal.ResetsAt = *reset
	}
	return refusal
}

// Error returns the original quota sentinel message.
func (e *NativeAllowanceExhausted) Error() string {
	return e.cause.Error()
}

// Unwrap exposes the original daily, weekly or monthly sentinel to errors.Is.
func (e *NativeAllowanceExhausted) Unwrap() error {
	return e.cause
}

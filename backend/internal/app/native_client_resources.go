package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	"github.com/TokenFlux/TokenRouter/internal/usage"
)

// native_client_resources.go presents native subscription facts and retained
// per-key usage to an approved Desktop grant. Purchased terms come from the
// native grant while current group permissions still decide model eligibility.
// Simultaneous daily and weekly constraints do not become additional money
// summed into the paid-period denominator shown by the shared status card.
//
// Status remains readable after exhaustion or expiry. Historical analytics use
// retained native key IDs after credential retirement, and failed queries remain
// errors. Display aggregates preserve their existing scope and never claim exact
// task settlement. Managed credential creation and retirement delegate to the
// existing native key owner, keeping product permission validation in one place.

// nativeClientResources adapts existing owners to scoped Desktop product reads.
type nativeClientResources struct {
	db            *sql.DB                            // authoritative database time reader
	subscriptions billing.UserSubscriptionRepository // native paid-period read owner
	keys          *apikey.APIKeyService              // native group and key owner
	usage         *usage.UsageService                // retained native analytics owner
	calendar      timezone.Calendar                  // existing daily quota calendar
	origin        string                             // canonical configured gateway origin
}

// nativeRecipientKeys maps approved bindings into existing native credential operations.
type nativeRecipientKeys struct{ keys *apikey.APIKeyService }

// Ensure creates or recovers an exact credential after native permission validation.
func (a nativeRecipientKeys) Ensure(ctx context.Context, r identity.NativeRecipient) (string, error) {
	spec, err := nativeKeySpec(r)
	if err != nil {
		return "", err
	}
	key, err := a.keys.EnsureNativeRecipient(ctx, spec)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(key.ID, 10), nil
}

// Revoke retires only the exact credential retained by the approved binding.
func (a nativeRecipientKeys) Revoke(ctx context.Context, r identity.NativeRecipient) error {
	spec, err := nativeKeySpec(r)
	if err != nil {
		return err
	}
	return a.keys.RevokeNativeRecipient(ctx, spec)
}

// nativeKeySpec validates decimal references before entering native credential operations.
func nativeKeySpec(r identity.NativeRecipient) (apikey.NativeRecipientKeySpec, error) {
	sub, err := identity.NativeDecimalID(r.SubscriptionID)
	if err != nil {
		return apikey.NativeRecipientKeySpec{}, err
	}
	group, err := identity.NativeDecimalID(r.GroupID)
	if err != nil {
		return apikey.NativeRecipientKeySpec{}, err
	}
	var key int64
	if r.KeyID != "" {
		key, err = identity.NativeDecimalID(r.KeyID)
		if err != nil {
			return apikey.NativeRecipientKeySpec{}, err
		}
	}
	return apikey.NativeRecipientKeySpec{KeyID: key, UserID: r.UserID, GrantID: r.GrantID, BindingID: r.BindingID, Credential: r.Credential, SubscriptionID: sub, GroupID: group}, nil
}

// selected reads the paid interval containing authoritative database time.
// A held interval still owns its consumed usage and must remain visible ahead
// of a queued successor. When no interval contains now, the latest past period
// supplies expiry and renewal information; an account with only future periods
// sees its earliest pending interval. Overlapping current intervals remain an
// explicit conflict, preventing readiness or a later start from choosing a
// different financial owner. Window normalization changes only the read snapshot.
func (r nativeClientResources) selected(ctx context.Context, c identity.NativeConnection) (*billing.UserSubscription, time.Time, error) {
	userID, err := identity.NativeDecimalID(c.AccountID)
	if err != nil {
		return nil, time.Time{}, err
	}
	var now time.Time
	if err := r.db.QueryRowContext(ctx, "SELECT NOW()").Scan(&now); err != nil {
		return nil, time.Time{}, err
	}
	subscriptions, err := r.subscriptions.ListByUserID(ctx, userID)
	if err != nil {
		return nil, time.Time{}, err
	}
	var current, past, future *billing.UserSubscription
	for index := range subscriptions {
		sub := &subscriptions[index]
		if !sub.HasNativePaidPeriod() {
			continue
		}
		normalizeNativeWindows(sub, now, r.calendar)
		if !now.Before(sub.StartsAt) && now.Before(sub.ExpiresAt) {
			if current != nil {
				return nil, now, identity.ErrNativeConflict
			}
			current = sub
		} else if !sub.StartsAt.After(now) {
			if past == nil || sub.StartsAt.After(past.StartsAt) {
				past = sub
			}
		} else if future == nil || sub.StartsAt.Before(future.StartsAt) {
			future = sub
		}
	}
	if current != nil {
		return current, now, nil
	}
	if past != nil {
		return past, now, nil
	}
	return future, now, nil
}

// Status emits the authoritative view shared by Desktop presentations.
// A positive paid remainder cannot override an exhausted daily window. Invalid
// finite observations remain errors, and no local timer renews the allowance.
func (r nativeClientResources) Status(ctx context.Context, c identity.NativeConnection) (*identity.NativeSubscriptionStatus, error) {
	sub, now, err := r.selected(ctx, c)
	if err != nil {
		return nil, err
	}
	status := &identity.NativeSubscriptionStatus{ContractVersion: 1, ObservedAt: now.UTC(), AccountID: c.AccountID, GrantID: c.GrantID, FundingMode: "subscription", Windows: []identity.NativeAllowanceWindow{}, Freshness: "current"}
	reason := "no_subscription"
	status.Reason = &reason

	if sub == nil {
		var paymentState string
		err := r.db.QueryRowContext(ctx, `SELECT state FROM gettok_native_purchases WHERE user_id=$1 ORDER BY created_at DESC,id DESC LIMIT 1`, c.AccountID).Scan(&paymentState)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			reason = paymentState
		}
		return status, nil
	}
	state := sub.EffectiveStatus(now)
	paymentState, successor, cancellation, err := r.paidState(ctx, c, sub, now)
	if err != nil {
		return nil, err
	}
	renewal := paymentState
	if successor && paymentState == "active" {
		renewal = "pending"
	}
	status.Subscription = &identity.NativeSubscriptionView{ID: strconv.FormatInt(sub.ID, 10), PlanID: strconv.FormatInt(sub.PlanID, 10), PlanName: sub.PaidTerms.PlanName, Status: state, StartsAt: sub.StartsAt.UTC(), EndsAt: sub.ExpiresAt.UTC(), RenewalStatus: renewal, CancellationEffectiveAt: cancellation}
	window, err := nativeAllowanceWindow("paid_period", sub.StartsAt, sub.ExpiresAt, sub.MonthlyLimitUSD, sub.MonthlyUsageUSD)
	if err != nil {
		return nil, err
	}
	status.Windows = append(status.Windows, window)
	if sub.DailyLimitUSD != nil {
		start := sub.StartsAt
		if sub.DailyWindowStart != nil {
			start = *sub.DailyWindowStart
		}
		end := sub.ExpiresAt
		if value := sub.DailyResetTime(r.calendar); value != nil {
			end = *value
		}
		window, err = nativeAllowanceWindow("daily", start, end, sub.DailyLimitUSD, sub.DailyUsageUSD)
		if err != nil {
			return nil, err
		}
		status.Windows = append(status.Windows, window)
	}
	if sub.WeeklyLimitUSD != nil {
		start := sub.StartsAt
		if sub.WeeklyWindowStart != nil {
			start = *sub.WeeklyWindowStart
		}
		end := sub.ExpiresAt
		if value := sub.WeeklyResetTime(); value != nil {
			end = *value
		}
		window, err = nativeAllowanceWindow("weekly", start, end, sub.WeeklyLimitUSD, sub.WeeklyUsageUSD)
		if err != nil {
			return nil, err
		}
		status.Windows = append(status.Windows, window)
	}
	status.Available = state == billing.SubscriptionStatusActive && sub.AvailableQuotaUSD() > 0 && nativePaymentStateAllowsInference(paymentState)
	if status.Available {
		status.Reason = nil
	} else {
		reason = state
		if state == billing.SubscriptionStatusActive {
			reason = "exhausted"
			if !nativePaymentStateAllowsInference(paymentState) {
				reason = paymentState
			}
		}
	}
	return status, nil
}

// Models intersects purchased model terms with current native group permission.
// The first qualified runtime uses OpenCode and OpenAI chat. Unsupported
// runtime or protocol combinations never appear as an automatic paid fallback.
func (r nativeClientResources) Models(ctx context.Context, c identity.NativeConnection) (*identity.NativeModelCatalog, error) {
	sub, now, err := r.selected(ctx, c)
	if err != nil {
		return nil, err
	}
	result := &identity.NativeModelCatalog{ContractVersion: 1, ObservedAt: now.UTC(), Models: []identity.NativeModel{}}
	if sub == nil || sub.EffectiveStatus(now) != billing.SubscriptionStatusActive || sub.AvailableQuotaUSD() <= 0 {
		return result, nil
	}
	paymentState, _, _, err := r.paidState(ctx, c, sub, now)
	if err != nil {
		return nil, err
	}
	if !nativePaymentStateAllowsInference(paymentState) || sub.PaidTerms.Validate() != nil {
		return result, nil
	}
	userID, err := identity.NativeDecimalID(c.AccountID)
	if err != nil {
		return nil, err
	}
	groups, err := r.keys.GetAvailableGroupsForScopeWithSubscription(ctx, userID, "personal", &sub.ID)
	if err != nil {
		return nil, err
	}
	for _, group := range groups {
		if !slices.Contains(sub.PaidTerms.GroupIDs, group.ID) {
			continue
		}
		for _, model := range sub.PaidTerms.Models {
			result.Models = append(result.Models, identity.NativeModel{ID: model, DisplayName: model, GroupID: strconv.FormatInt(group.ID, 10), GroupName: group.Name, SubscriptionID: strconv.FormatInt(sub.ID, 10), RuntimeID: "opencode", Protocol: "openai-chat", Endpoint: r.origin + "/v1", Available: true})
		}
	}
	return result, nil
}

// Usage reads retained key aggregates over an explicit UTC calendar range.
// Retired inference credentials remain valid history identifiers. Invalid dates,
// missing key identity and failed analytics never become successful empty data.
func (r nativeClientResources) Usage(ctx context.Context, c identity.NativeConnection, recipient identity.NativeRecipient, startDate, endDate string) (any, error) {
	if strconv.FormatInt(recipient.UserID, 10) != c.AccountID {
		return nil, identity.ErrNativeUnauthorized
	}
	keyID, err := identity.NativeDecimalID(recipient.KeyID)
	if err != nil {
		return nil, err
	}
	start, err := time.Parse("2006-01-02", startDate)
	if err != nil {
		return nil, identity.ErrNativeInvalid
	}
	last, err := time.Parse("2006-01-02", endDate)
	if err != nil {
		return nil, identity.ErrNativeInvalid
	}
	end := last.AddDate(0, 0, 1)
	if !end.After(start) || end.Sub(start) > 31*24*time.Hour {
		return nil, identity.ErrNativeInvalid
	}

	// Check durable custody before reading aggregates. Pending completion and
	// retained settlements whose analytical row was removed both remain unknown.
	if err = r.checkUsageCompleteness(ctx, keyID, recipient.UserID, start, end); err != nil {
		return nil, err
	}
	stats, err := r.usage.GetAPIKeyModelStats(ctx, keyID, start, end)
	if err != nil {
		return nil, err
	}
	// Retention may run while aggregates are read through their existing owner.
	// Recheck afterward so a concurrent deletion cannot publish a successful zero.
	if err = r.checkUsageCompleteness(ctx, keyID, recipient.UserID, start, end); err != nil {
		return nil, err
	}
	if stats == nil {
		stats = []usage.ModelStat{}
	}
	return struct {
		AnalyticsStatus string            `json:"analyticsStatus"` // explicit successful analytics availability
		Timezone        string            `json:"timezone"`        // normalized observation calendar time zone
		ModelStats      []usage.ModelStat `json:"model_stats"`     // retained per-key model aggregate facts
	}{"available", "UTC", stats}, nil
}

// checkUsageCompleteness refuses analytics whose durable custody is unresolved.
// Accepted work before the range end can still complete inside it. Reconciled
// settlement remains evidence that a missing analytical row is unavailable,
// including after ordinary log retention removes that row. The admission and
// reconciliation times conservatively include delayed work without assuming
// that an absent row meant zero measured cost. Call before and after aggregate
// reads to detect deletion while the existing analytics owner is answering.
func (r nativeClientResources) checkUsageCompleteness(ctx context.Context, keyID, userID int64, start, end time.Time) error {
	var incomplete bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gettok_native_admissions a
 WHERE a.api_key_id=$1 AND a.user_id=$2 AND a.accepted_at<$3 AND (
 a.state IN ('accepted','held') OR (a.completion_command IS NOT NULL AND a.usage_reconciled_at IS NULL)
 OR (a.state='settled' AND (a.accepted_at>=$4 OR a.usage_reconciled_at>=$4) AND NOT EXISTS(
 SELECT 1 FROM usage_logs u WHERE u.api_key_id=a.api_key_id
 AND COALESCE(u.billing_user_id,u.user_id)=a.user_id
 AND COALESCE(u.billing_key,u.request_id)=a.settlement_request_id))))`, keyID, userID, end, start).Scan(&incomplete)
	if err != nil {
		return err
	}
	if incomplete {
		return identity.ErrNativeUsageIncomplete
	}
	return nil
}

// nativeAllowanceWindow preserves null and unlimited meanings at the display
// boundary. Finite native amounts use eight decimal places; this formatting
// does not establish payment authority or change the stored settlement result.
func nativeAllowanceWindow(kind string, start, end time.Time, limit *float64, used float64) (identity.NativeAllowanceWindow, error) {
	result := identity.NativeAllowanceWindow{Kind: kind, Unit: "USD", StartsAt: start.UTC(), EndsAt: end.UTC()}
	if math.IsNaN(used) || math.IsInf(used, 0) || used < 0 {
		return result, fmt.Errorf("invalid native allowance usage")
	}
	usedText := strconv.FormatFloat(used, 'f', 8, 64)
	result.Used = &usedText
	if limit != nil && (math.IsNaN(*limit) || math.IsInf(*limit, 0)) {
		return result, fmt.Errorf("invalid native allowance limit")
	}
	if limit == nil || *limit <= 0 {
		result.Unlimited = true
		return result, nil
	}
	remaining := max(0, *limit-used)
	limitText, remainingText := strconv.FormatFloat(*limit, 'f', 8, 64), strconv.FormatFloat(remaining, 'f', 8, 64)
	result.Limit = &limitText
	result.Remaining = &remainingText
	return result, nil
}

// normalizeNativeWindows projects only eligible daily and weekly maintenance at
// the database observation instant. The paid-period counter remains untouched;
// persistence and rechecks still belong to native admission before inference.
func normalizeNativeWindows(sub *billing.UserSubscription, now time.Time, calendar timezone.Calendar) {
	if start, reset := sub.AutomaticDailyWindowStartWithCalendar(now, calendar); reset {
		sub.DailyWindowStart = &start
		sub.DailyUsageUSD = 0
	}
	if sub.NeedsWeeklyResetAt(now) {
		start := calendar.StartOfDay(now)
		sub.WeeklyWindowStart = &start
		sub.WeeklyUsageUSD = 0
	}
}

// paidState joins the selected grant to its original recurring purchase only.
// A later repurchase cannot replace the old period's hold or cancellation facts.
// Future paid successors describe pending renewal without activating allowance.
func (r nativeClientResources) paidState(ctx context.Context, c identity.NativeConnection, sub *billing.UserSubscription, now time.Time) (string, bool, *time.Time, error) {
	var state string
	var successor bool
	var cancellation *time.Time
	err := r.db.QueryRowContext(ctx, `SELECT p.state,EXISTS(SELECT 1 FROM gettok_native_paid_cycles n WHERE n.purchase_id=p.id AND n.starts_at>$3 AND n.grant_id IS NOT NULL),p.cancellation_effective_at FROM gettok_native_paid_cycles cycle JOIN gettok_native_purchases p ON p.id=cycle.purchase_id WHERE cycle.id=$1 AND p.user_id=$2 AND cycle.grant_id=$4`, *sub.NativePaidCycleID, c.AccountID, now, sub.ID).Scan(&state, &successor, &cancellation)
	if errors.Is(err, sql.ErrNoRows) {
		return "unknown", false, nil, nil
	}
	if cancellation != nil {
		utc := cancellation.UTC()
		cancellation = &utc
	}
	return state, successor, cancellation, err
}

// nativePaymentStateAllowsInference mirrors the native owner's paid-period gate.
// Canceled renewal preserves a paid interval; held or unknown collection does
// not authorize new work before its durable obligation is resolved.
func nativePaymentStateAllowsInference(state string) bool {
	return state == "active" || state == "cancel_scheduled" || state == "past_due" || state == "canceled"
}

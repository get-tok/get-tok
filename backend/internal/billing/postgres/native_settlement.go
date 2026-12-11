package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/routing/capability"
)

// native_settlement.go accounts for completed native subscription requests using
// their durable admission. The original paid grant owns the charge even when
// completion arrives after renewal, cancellation, expiry or key rotation. Full
// actual cost is retained and partitioned between purchased allowance and the
// operator; this profile never charges an uncovered amount to the user's wallet.
//
// A payer lock serializes settlement with new admission. Original daily and
// weekly anchors constrain the covered amount without resetting newer counters.
// Admission custody retains historical window totals after current counters
// advance. The financial deduplication claim, allowance update, actual cost and
// admission release commit together in the existing settlement transaction.
// Inconsistent attribution remains unresolved rather than borrowing another
// period. A cost above the qualified bound holds further native admissions.

// nativeSettlementRow retains original admission facts and the immutable grant.
type nativeSettlementRow struct {
	userID, keyID, grantID, groupID        int64           // original accepted ownership identities
	cycle, policy, model, state, requestID string          // retained accepted financial facts
	acceptedAt                             time.Time       // primary database acceptance instant
	daily, weekly                          sql.NullTime    // original simultaneous quota anchors
	maxCost                                float64         // qualified per-request exposure ceiling
	actual, covered, operator              sql.NullFloat64 // already committed cost partition
	startsAt, endsAt                       time.Time       // exact paid cycle interval, never the shortened grant end
	dailyLimit, weeklyLimit                sql.NullFloat64 // optional overlapping quota limits
	periodLimit, periodUsed                float64         // original purchased allowance counter
	terms                                  []byte          // immutable purchased request pricing
}

// applyNativeUsage commits the original-period charge without wallet fallback.
// Its caller owns the transaction and payer lock. A retained admission is the
// only acceptable authority for this branch; neither current key settings nor
// another subscription may replace the accepted payer, cycle or request policy.
//
// Purchased coverage is limited independently by the original period, daily and
// weekly windows. Their common covered amount and operator excess retain the full
// actual charge. Deduplication, counters, retained outcome and capacity release
// commit together, including when the original period is already expired.
func (r *SettlementStore) applyNativeUsage(ctx context.Context, tx *sql.Tx, cmd *billing.UsageBillingCommand, result *billing.UsageBillingApplyResult) error {
	native := cmd.NativeUsage
	if native == nil || native.Policy != billing.NativeSubscriptionOnlyV1 || cmd.APIKeyBillingMode != billing.APIKeyBillingModeSubscription || cmd.PreferredSubscriptionID == nil || *cmd.PreferredSubscriptionID != native.GrantID || cmd.GroupID == nil {
		return billing.ErrNativeAdmissionInvalid
	}
	var row nativeSettlementRow
	// Acceptance is checked against the immutable paid cycle, not the grant end.
	// An early renewal can end the grant later than work it already accepted.
	err := tx.QueryRowContext(ctx, `SELECT a.user_id,a.api_key_id,a.grant_id,a.group_id,a.cycle_id,a.policy,a.model,a.state,
 COALESCE(a.settlement_request_id,''),a.accepted_at,a.daily_window_start,a.weekly_window_start,a.max_cost_usd,
 a.actual_cost_usd,a.customer_covered_usd,a.operator_covered_usd,c.starts_at,c.ends_at,
 s.daily_limit_usd,s.weekly_limit_usd,s.monthly_limit_usd,s.monthly_usage_usd,s.paid_terms
 FROM gettok_native_admissions a JOIN user_subscriptions s ON s.id=a.grant_id
 JOIN gettok_native_paid_cycles c ON c.id=a.cycle_id
 WHERE a.id=$1 AND s.native_paid_cycle_id=a.cycle_id AND s.user_id=a.user_id AND s.funding_policy=a.policy
 FOR UPDATE OF a,s`, native.AdmissionID).Scan(&row.userID, &row.keyID, &row.grantID, &row.groupID, &row.cycle, &row.policy, &row.model, &row.state,
		&row.requestID, &row.acceptedAt, &row.daily, &row.weekly, &row.maxCost, &row.actual, &row.covered, &row.operator,
		&row.startsAt, &row.endsAt, &row.dailyLimit, &row.weeklyLimit, &row.periodLimit, &row.periodUsed, &row.terms)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ErrNativeAdmissionInvalid
	}
	if err != nil {
		return err
	}
	if row.userID != cmd.UserID || row.keyID != cmd.APIKeyID || row.grantID != native.GrantID || row.groupID != *cmd.GroupID || row.cycle != native.CycleID || row.policy != native.Policy || !row.acceptedAt.Equal(native.AcceptedAt) || row.acceptedAt.Before(row.startsAt) || !row.acceptedAt.Before(row.endsAt) {
		return billing.ErrNativeAdmissionInvalid
	}
	if row.state == "settled" {
		if row.requestID != cmd.RequestID || !row.actual.Valid || !row.covered.Valid || !row.operator.Valid {
			return billing.ErrNativeAdmissionInvalid
		}
		result.Applied = false
		setNativeBillingResult(result, row.grantID, row.actual.Float64, row.covered.Float64, row.operator.Float64, cmd.BaseAmountUSD)
		return nil
	}
	if row.state != "accepted" && row.state != "held" {
		return billing.ErrNativeAdmissionInvalid
	}
	var terms billing.NativePaidTerms
	if json.Unmarshal(row.terms, &terms) != nil || terms.Validate() != nil {
		return billing.ErrNativeAdmissionInvalid
	}
	actual := cmd.BillableAmountUSD
	if cmd.BaseAmountUSD > 0 {
		rate := 1.0
		if saved, ok := terms.GroupRates[row.groupID]; ok {
			rate = saved
		}
		actual = cmd.BaseAmountUSD * rate
	}
	if actual < 0 || math.IsNaN(actual) || math.IsInf(actual, 0) {
		return billing.ErrNativeAdmissionInvalid
	}
	actual = billing.QuantizeUsageBillingAmount(actual)
	covered := math.Min(actual, math.Max(0, row.periodLimit-row.periodUsed))
	// Retained admissions preserve the original short window after today's
	// counter advances. Late work cannot consume or reset that newer window.
	var dailyUsed, weeklyUsed float64
	err = tx.QueryRowContext(ctx, `SELECT
 COALESCE(SUM(customer_covered_usd) FILTER(WHERE daily_window_start IS NOT DISTINCT FROM $2),0),
 COALESCE(SUM(customer_covered_usd) FILTER(WHERE weekly_window_start IS NOT DISTINCT FROM $3),0)
 FROM gettok_native_admissions WHERE grant_id=$1 AND state='settled'`, row.grantID, row.daily, row.weekly).Scan(&dailyUsed, &weeklyUsed)
	if err != nil {
		return err
	}
	if row.dailyLimit.Valid && row.dailyLimit.Float64 > 0 {
		covered = math.Min(covered, math.Max(0, row.dailyLimit.Float64-dailyUsed))
	}
	if row.weeklyLimit.Valid && row.weeklyLimit.Float64 > 0 {
		covered = math.Min(covered, math.Max(0, row.weeklyLimit.Float64-weeklyUsed))
	}
	covered = billing.QuantizeUsageBillingAmount(covered)
	operator := billing.QuantizeUsageBillingAmount(math.Max(0, actual-covered))
	_, err = tx.ExecContext(ctx, `UPDATE user_subscriptions SET monthly_usage_usd=monthly_usage_usd+$2,
 daily_usage_usd=daily_usage_usd+CASE WHEN daily_window_start IS NOT DISTINCT FROM $3 AND daily_limit_usd>0 THEN $2 ELSE 0 END,
 weekly_usage_usd=weekly_usage_usd+CASE WHEN weekly_window_start IS NOT DISTINCT FROM $4 AND weekly_limit_usd>0 THEN $2 ELSE 0 END,
 updated_at=NOW() WHERE id=$1`, row.grantID, covered, row.daily, row.weekly)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE gettok_native_admissions SET state='settled',actual_cost_usd=$2,customer_covered_usd=$3,operator_covered_usd=$4,settlement_request_id=$5,updated_at=NOW() WHERE id=$1`, native.AdmissionID, actual, covered, operator, cmd.RequestID)
	if err != nil {
		return err
	}
	if actual > row.maxCost {
		// A violated qualification ceiling stops further native admissions. The
		// measured cost remains committed so recovery cannot erase operator exposure.
		_, err = tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET state='held',updated_at=NOW() WHERE id=(SELECT purchase_id FROM gettok_native_paid_cycles WHERE id=$1)`, row.cycle)
		if err != nil {
			return err
		}
	}
	setNativeBillingResult(result, row.grantID, actual, covered, operator, cmd.BaseAmountUSD)
	if cmd.APIKeyQuotaCost > 0 {
		result.APIKeyQuotaExhausted, err = incrementUsageBillingAPIKeyQuota(ctx, tx, cmd.APIKeyID, actual)
		if err != nil {
			return err
		}
	}
	if cmd.APIKeyRateLimitCost > 0 {
		if err = incrementUsageBillingAPIKeyRateLimit(ctx, tx, cmd.APIKeyID, actual); err != nil {
			return err
		}
	}
	if cmd.ProviderQuotaCost > 0 && (strings.EqualFold(cmd.ProviderType, capability.ProviderTypeAPIKey) || strings.EqualFold(cmd.ProviderType, capability.ProviderTypeBedrock)) {
		result.QuotaState, err = incrementUsageBillingProviderQuota(ctx, tx, cmd.ProviderID, cmd.ProviderQuotaCost, r.providerOutbox)
	}
	return err
}

// setNativeBillingResult exposes the retained partition on first use and replay.
// Wallet and balance observation stay absent. Pricing reports the full actual
// cost rate, while source allocations identify only covered purchased allowance.
func setNativeBillingResult(result *billing.UsageBillingApplyResult, grantID int64, actual, covered, operator, base float64) {
	result.NativeActualCostUSD = actual
	result.NativePaid = true
	result.SubscriptionAmountUSD = covered
	result.OperatorCoveredUSD = operator
	result.BillingAllocations = []billing.BillingAllocation{{Type: billing.BillingAllocationTypeSubscription, SubscriptionID: &grantID, AmountUSD: covered}}
	if base > 0 {
		rate := actual / base
		result.EffectiveRateMultiplier = &rate
	}
}

// readNativeReplay returns retained native costs after ordinary financial deduplication.
// The saved request, key and payer must match. Missing custody cannot silently
// turn a financial replay into an unobserved zero-cost completion.
//
// The caller has already matched the ordinary financial fingerprint. This read
// restores the native partition for analytical repair without allocating another
// grant or touching a balance. It deliberately treats missing retained evidence
// as an error, because a deduplication row alone cannot reconstruct those amounts.
func readNativeReplay(ctx context.Context, tx *sql.Tx, cmd *billing.UsageBillingCommand) (*billing.UsageBillingApplyResult, error) {
	result := &billing.UsageBillingApplyResult{Applied: false}
	var actual, covered, operator float64
	err := tx.QueryRowContext(ctx, `SELECT actual_cost_usd,customer_covered_usd,operator_covered_usd FROM gettok_native_admissions WHERE id=$1 AND user_id=$2 AND api_key_id=$3 AND settlement_request_id=$4 AND state='settled'`, cmd.NativeUsage.AdmissionID, cmd.UserID, cmd.APIKeyID, cmd.RequestID).Scan(&actual, &covered, &operator)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	if err != nil {
		return nil, err
	}
	setNativeBillingResult(result, cmd.NativeUsage.GrantID, actual, covered, operator, cmd.BaseAmountUSD)
	return result, nil
}

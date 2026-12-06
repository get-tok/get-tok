package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/usage"
)

// shared_billing.go repairs the analytical projection after a durably accepted
// legacy completion eventually commits its financial transaction. The financial
// receipt remains the source of charged amounts. This writer locates exactly
// one existing request using the captured financial key, API key, and payer;
// it neither creates historical usage nor reconstructs an absent request from
// incomplete monetary evidence. Missing or ambiguous rows remain visible to
// the recovery owner for bounded retry and eventual operator reconciliation.
//
// A repair replaces monetary fields and rebuilds affected existing dashboard
// and dimensional aggregates in the same SQL transaction. Ordinary successful
// completions whose analytical row already matches perform no rebuild. Repeated
// recovery therefore has no additive financial or analytical effect, including
// after an uncertain receipt acknowledgement. Native query caches retain their
// existing expiration behavior; notification delivery is outside this method.

// ReconcileSharedBilling repairs an existing usage row from committed funding.
// False means the asynchronous analysis row has not appeared yet. An error
// leaves raw data and both rollup families unchanged for a later bounded retry.
// Call only inside DashboardAggregationService.ReconcileCommittedUsage so all
// aggregation writers share exclusion before this method reads the raw row.
func (r *Store) ReconcileSharedBilling(ctx context.Context, cmd billing.UsageBillingCommand, result *billing.UsageBillingApplyResult) (bool, error) {
	if r == nil || r.db == nil || result == nil {
		return false, errors.New("shared billing analysis requires database and receipt")
	}
	allocationRecords := result.BillingAllocations
	if allocationRecords == nil {
		allocationRecords = []billing.BillingAllocation{}
	}
	allocations, err := json.Marshal(allocationRecords)
	if err != nil {
		return false, err
	}
	var subscriptionID *int64
	for _, allocation := range result.BillingAllocations {
		if allocation.Type == billing.BillingAllocationTypeSubscription && allocation.SubscriptionID != nil {
			subscriptionID = allocation.SubscriptionID
			break
		}
	}
	billingType := usage.BillingTypeBalance
	if result.NativePaid || result.SubscriptionAmountUSD > 0 {
		billingType = usage.BillingTypeSubscription
	}
	actual := result.SubscriptionAmountUSD + result.BalanceAmountUSD
	if result.NativePaid {
		actual = result.NativeActualCostUSD
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT id,created_at,(
		actual_cost=$3::numeric(20,10) AND subscription_amount_usd=$4::numeric(20,10) AND balance_amount_usd=$5::numeric(20,10)
		AND billing_allocations=$6::jsonb AND subscription_id IS NOT DISTINCT FROM $7
		AND billing_type=$8 AND ($9::numeric(10,4) IS NULL OR rate_multiplier=$9::numeric(10,4))) IS TRUE
		FROM usage_logs WHERE api_key_id=$1 AND COALESCE(billing_key,request_id)=$2
		AND COALESCE(billing_user_id,user_id)=$10 LIMIT 2 FOR UPDATE`,
		cmd.APIKeyID, cmd.RequestID, actual, result.SubscriptionAmountUSD, result.BalanceAmountUSD, string(allocations), subscriptionID, int16(billingType), result.EffectiveRateMultiplier, cmd.UserID)
	if err != nil {
		return false, err
	}
	var id int64
	var createdAt time.Time
	var matches bool
	count := 0
	for rows.Next() {
		count++
		if err := rows.Scan(&id, &createdAt, &matches); err != nil {
			_ = rows.Close()
			return false, err
		}
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return false, err
	}
	if count == 0 {
		return false, nil
	}
	if count != 1 {
		return false, errors.New("shared billing financial identity matches multiple analysis rows")
	}
	if matches {
		return true, nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE usage_logs SET actual_cost=$3,subscription_amount_usd=$4,balance_amount_usd=$5,
		billing_allocations=$6::jsonb,subscription_id=$7,billing_type=$8,rate_multiplier=COALESCE($9,rate_multiplier)
		WHERE id=$1 AND created_at=$2`, id, createdAt, actual, result.SubscriptionAmountUSD, result.BalanceAmountUSD, string(allocations), subscriptionID, int16(billingType), result.EffectiveRateMultiplier)
	if err != nil {
		return false, err
	}
	// Reuse the native repair operations under this transaction. A failed rollup
	// cannot acknowledge the receipt while leaving its raw amount unreconciled.
	aggregates := NewAggregationStoreWithSQL(tx, r.calendar)
	end := createdAt.Add(time.Nanosecond)
	if err := aggregates.RecomputeRange(ctx, createdAt, end); err != nil {
		return false, err
	}
	if err := aggregates.RecomputeUsageAnalyticsRange(ctx, createdAt, end); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

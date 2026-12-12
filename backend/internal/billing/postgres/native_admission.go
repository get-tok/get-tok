package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/billing"
)

// native_admission.go serializes the bounded native subscription request profile.
// Every accepted request retains its original paid cycle before upstream work.
// Outstanding records consume payer-wide capacity until durable settlement,
// including delayed completion and unknown upstream outcomes across restarts.
// Their count and purchased cost ceiling bound operator exposure across keys.
//
// Renewal selection follows the existing purchase only and never creates quota.
// A dormant managed credential can advance to an already paid current cycle,
// while final admission rechecks primary authority, time, limits and binding.
// Ordinary keys and ordinary subscription funding do not enter this profile.
// Daily and weekly anchors are normalized under the same payer lock used by
// settlement, and the purchased paid-period anchor is never reset to thirty days.

// NativePreparedGrant exposes only the purchased request bounds and current grant.
type NativePreparedGrant struct {
	ID    int64                   // effective native grant
	Terms billing.NativePaidTerms // immutable inference profile
}

// NativeAuthorityCheck delegates central proof to its existing persistence owner.
// The adapter invokes this SQL-only callback before taking payer or native grant
// locks. Its result cannot replace the final exact session-reference comparison.
type NativeAuthorityCheck func(context.Context, *sql.Tx, int64, string) error

// PrepareNativeGrant advances a managed key to a paid successor in its purchase.
// The caller has checked current application authority. This operation still
// checks primary credential and grant ownership, and changes neither money nor
// allowance. A missing paid successor is an explicit unavailable result.
//
// The payer lock orders this handoff with settlement and admission. Updating the
// key and recipient together prevents their funding views from disagreeing;
// credential revision remains stable so an existing revocation request still owns
// the same secret after renewal.
func (r *SettlementStore) PrepareNativeGrant(ctx context.Context, userID, keyID, groupID int64, epoch, credential string) (*NativePreparedGrant, error) {
	if credential == "" {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	// The following transaction owns both funding selection and its dependent
	// writes. Deferred rollback leaves neither a partial handoff nor an accepted slot.
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = lockUsageBillingUser(ctx, tx, userID); err != nil {
		return nil, err
	}
	var value NativePreparedGrant
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT s.id,s.paid_terms
 FROM api_keys k JOIN gettok_native_recipients b ON b.key_id=k.id AND b.key_secret=k.key
 JOIN gettok_native_grants g ON g.id=b.grant_id
 JOIN gettok_native_paid_cycles old ON old.grant_id=b.subscription_id
 JOIN gettok_native_purchases p ON p.id=old.purchase_id
 JOIN gettok_native_paid_cycles current ON current.purchase_id=p.id
 JOIN user_subscriptions s ON s.id=current.grant_id
 WHERE k.id=$1 AND k.user_id=$2 AND k.group_id=$3 AND k.key=$6 AND k.deleted_at IS NULL AND k.status='active'
 AND b.state='active' AND b.user_id=$2 AND g.user_id=$2 AND g.authority_epoch=$4
 AND g.revoked_at IS NULL AND g.expires_at>clock_timestamp()
 AND p.user_id=$2 AND p.state IN ('active','cancel_scheduled','past_due','canceled')
 AND s.user_id=$2 AND s.deleted_at IS NULL AND s.refund_hold_operation_id IS NULL
 AND s.funding_policy=$5 AND s.starts_at<=clock_timestamp() AND s.expires_at>clock_timestamp()
 AND s.status IN ('active','pending') ORDER BY s.starts_at DESC LIMIT 1 FOR UPDATE OF s`, keyID, userID, groupID, epoch, billing.NativeSubscriptionOnlyV1, credential).Scan(&value.ID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &value.Terms) != nil || value.Terms.Validate() != nil || !slices.Contains(value.Terms.GroupIDs, groupID) {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	// A funding-only handoff keeps credential generation stable so the existing
	// Desktop revocation identity remains valid after an offline period renewal.
	if _, err = tx.ExecContext(ctx, `UPDATE api_keys SET preferred_subscription_id=$2,updated_at=NOW() WHERE id=$1 AND preferred_subscription_id IS DISTINCT FROM $2`, keyID, value.ID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE gettok_native_recipients SET subscription_id=$2,updated_at=NOW() WHERE key_id=$1 AND subscription_id<>$2`, keyID, value.ID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &value, nil
}

// AdmitNativeUsage retains one accepted operation under the original paid period.
// The payer lock serializes remaining allowance and outstanding capacity across
// every key and replica. A reserved slot is not refunded on HTTP completion;
// only committed settlement or explicit evidence of no upstream work releases it.
//
// Primary database time is sampled after acquiring all authority and payer locks.
// Credential continuity is then rechecked against the exact current key before
// simultaneous quota anchors and the accepted record commit together. Failure
// returns no accepted identity and leaves upstream dispatch unauthorized.
func (r *SettlementStore) AdmitNativeUsage(ctx context.Context, request billing.NativeAdmissionRequest, checks ...NativeAuthorityCheck) (*billing.NativeUsageAttribution, error) {
	if request.UserID <= 0 || request.KeyID <= 0 || request.GrantID <= 0 || request.GroupID <= 0 || request.InputBytes <= 0 || request.OutputTokens <= 0 || request.AuthorityEpoch == "" || request.KeyCredential == "" || request.CurrentAccountVersion == nil {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	// The following transaction owns both funding selection and its dependent
	// writes. Deferred rollback leaves neither a partial handoff nor an accepted slot.
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var verifiedCentralSession string
	var verifiedCentral bool
	err = tx.QueryRowContext(ctx, `SELECT g.central_session_id,u.central_managed
 FROM api_keys k JOIN gettok_native_recipients b ON b.key_id=k.id AND b.key_secret=k.key
 JOIN gettok_native_grants g ON g.id=b.grant_id JOIN users u ON u.id=g.user_id
 WHERE k.id=$1 AND k.key=$2 AND k.user_id=$3 AND b.user_id=$3 AND g.user_id=$3
 AND g.authority_epoch=$4`, request.KeyID, request.KeyCredential, request.UserID, request.AuthorityEpoch).
		Scan(&verifiedCentralSession, &verifiedCentral)
	if err != nil {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	if verifiedCentral || verifiedCentralSession != "" {
		if !verifiedCentral || verifiedCentralSession == "" || len(checks) != 1 || checks[0] == nil {
			return nil, billing.ErrNativeAdmissionInvalid
		}
		if err = checks[0](ctx, tx, request.UserID, verifiedCentralSession); err != nil {
			return nil, err
		}
	}
	if err = lockUsageBillingUser(ctx, tx, request.UserID); err != nil {
		return nil, err
	}
	var row usageBillingSubscriptionRow
	var securityVersion int64
	var grantExpires time.Time
	var email, passwordHash, currentCentralSession string
	var currentCentral bool
	var cycle string
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT s.id,s.plan_id,s.starts_at,s.expires_at,s.daily_window_start,s.weekly_window_start,s.monthly_window_start,
 s.daily_limit_usd,s.weekly_limit_usd,s.monthly_limit_usd,s.daily_usage_usd,s.weekly_usage_usd,s.monthly_usage_usd,s.native_paid_cycle_id,s.paid_terms,g.security_version,u.email,u.password_hash,g.central_session_id,u.central_managed,g.expires_at
 FROM user_subscriptions s JOIN gettok_native_paid_cycles cycle ON cycle.id=s.native_paid_cycle_id
 JOIN gettok_native_purchases p ON p.id=cycle.purchase_id
 JOIN api_keys k ON k.id=$2 AND k.preferred_subscription_id=s.id AND k.user_id=s.user_id
 JOIN gettok_native_recipients b ON b.key_id=k.id AND b.key_secret=k.key AND b.subscription_id=s.id
 JOIN gettok_native_grants g ON g.id=b.grant_id JOIN users u ON u.id=s.user_id
 WHERE s.id=$3 AND s.user_id=$1 AND k.group_id=$4 AND k.billing_mode='subscription' AND k.key=$7
 AND k.deleted_at IS NULL AND k.status='active' AND NOT k.team_owner_disabled AND k.team_id IS NULL
 AND b.state='active' AND b.user_id=$1 AND g.user_id=$1 AND g.authority_epoch=$5
 AND g.revoked_at IS NULL AND g.expires_at>clock_timestamp() AND u.status='active' AND u.deleted_at IS NULL
 AND p.state IN ('active','cancel_scheduled','past_due','canceled')
 AND s.funding_policy=$6 AND s.deleted_at IS NULL AND s.refund_hold_operation_id IS NULL
 AND s.starts_at<=clock_timestamp() AND s.expires_at>clock_timestamp() AND s.status IN ('active','pending') FOR UPDATE OF s FOR SHARE OF g,b,k`,
		request.UserID, request.KeyID, request.GrantID, request.GroupID, request.AuthorityEpoch, billing.NativeSubscriptionOnlyV1, request.KeyCredential).
		Scan(&row.ID, &row.PlanID, &row.StartsAt, &row.ExpiresAt, &row.DailyWindowStart, &row.WeeklyWindowStart, &row.MonthlyWindowStart,
			&row.DailyLimitUSD, &row.WeeklyLimitUSD, &row.MonthlyLimitUSD, &row.DailyUsageUSD, &row.WeeklyUsageUSD, &row.MonthlyUsageUSD, &cycle, &raw, &securityVersion, &email, &passwordHash, &currentCentralSession, &currentCentral, &grantExpires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	if err != nil {
		return nil, err
	}
	// The payer lock retains these exact current credential fields until the
	// admission commits. A prior cached or pre-lock check cannot override them.
	if currentCentral != verifiedCentral || currentCentralSession != verifiedCentralSession {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	// Re-evaluate absolute proof deadlines after payer and grant lock waits.
	// The owner already holds these same central locks, so this read adds no
	// reverse lock acquisition and performs no provider I/O inside the transaction.
	if currentCentral {
		if err = checks[0](ctx, tx, request.UserID, currentCentralSession); err != nil {
			return nil, err
		}
	}
	if !currentCentral && request.CurrentAccountVersion(email, passwordHash) != securityVersion {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	// A grant or binding writer can outlive the interval even after the payer
	// lock succeeds. Evaluate all absolute deadlines after those final lock waits;
	// this same database instant owns both accepted custody and short-window anchors.
	var now time.Time
	if err = tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return nil, err
	}
	if now.Before(row.StartsAt) || !now.Before(row.ExpiresAt) || !now.Before(grantExpires) {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	var terms billing.NativePaidTerms
	if json.Unmarshal(raw, &terms) != nil || terms.Validate() != nil || !slices.Contains(terms.GroupIDs, request.GroupID) || !slices.Contains(terms.Models, request.Model) || request.InputBytes > terms.MaxInputBytes || request.OutputTokens > terms.MaxOutputTokens {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	// Quota may have changed since HTTP authorization. Preserve the exact
	// locked window refusal, even when outstanding capacity is also full.
	// A missing purchased limit is invalid, not confirmed exhaustion.
	snapshot := settlementSubscriptionSnapshot(row)
	snapshot.NativePaidPeriod = true
	snapshot = billing.NormalizeSettlementSubscription(snapshot, now.In(r.calendar.Now().Location()))
	remaining := snapshot.MonthlyLimitUSD
	if remaining == nil {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	if *remaining <= snapshot.MonthlyUsageUSD {
		return nil, r.nativeAllowanceExhausted(snapshot, cycle, terms, billing.ErrMonthlyLimitExceeded)
	}
	if snapshot.DailyLimitUSD != nil && *snapshot.DailyLimitUSD > 0 && snapshot.DailyUsageUSD >= *snapshot.DailyLimitUSD {
		return nil, r.nativeAllowanceExhausted(snapshot, cycle, terms, billing.ErrDailyLimitExceeded)
	}
	if snapshot.WeeklyLimitUSD != nil && *snapshot.WeeklyLimitUSD > 0 && snapshot.WeeklyUsageUSD >= *snapshot.WeeklyLimitUSD {
		return nil, r.nativeAllowanceExhausted(snapshot, cycle, terms, billing.ErrWeeklyLimitExceeded)
	}
	// Older paid profiles can retain larger per-request ceilings after expiry.
	// Count and sum the same payer-wide custody under this lock, so a cheaper
	// successor profile cannot add work beyond its declared total exposure envelope.
	var outstanding int
	var withinExposure bool
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(max_cost_usd),0)+$2::numeric<=$3::numeric*$2::numeric
 FROM gettok_native_admissions WHERE user_id=$1 AND state IN ('accepted','held')`, request.UserID, terms.MaxRequestCostUSD, terms.MaxAccepted).Scan(&outstanding, &withinExposure); err != nil {
		return nil, err
	}
	if outstanding >= terms.MaxAccepted || !withinExposure {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	// Short-window normalization and accepted custody commit together. A later
	// completion uses these retained anchors even after current counters have advanced.
	_, err = tx.ExecContext(ctx, `UPDATE user_subscriptions SET daily_window_start=$2,weekly_window_start=$3,daily_usage_usd=$4,weekly_usage_usd=$5,updated_at=NOW() WHERE id=$1`, row.ID, snapshot.DailyWindowStart, snapshot.WeeklyWindowStart, snapshot.DailyUsageUSD, snapshot.WeeklyUsageUSD)
	if err != nil {
		return nil, err
	}
	var nonce [24]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	attribution := &billing.NativeUsageAttribution{AdmissionID: hex.EncodeToString(nonce[:]), CycleID: cycle, GrantID: row.ID, AcceptedAt: now, Policy: billing.NativeSubscriptionOnlyV1}
	_, err = tx.ExecContext(ctx, `INSERT INTO gettok_native_admissions(id,user_id,api_key_id,grant_id,cycle_id,group_id,model,policy,accepted_at,daily_window_start,weekly_window_start,max_cost_usd)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, attribution.AdmissionID, request.UserID, request.KeyID, row.ID, cycle, request.GroupID, request.Model, attribution.Policy, now, snapshot.DailyWindowStart, snapshot.WeeklyWindowStart, terms.MaxRequestCostUSD)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return attribution, nil
}

// nativeAllowanceExhausted describes a locked quota refusal for the client.
// The normalized snapshot supplies the usage and window anchors this admission
// checked, so the description names the binding window even when another full
// window was checked first. A snapshot that cannot form a native paid period
// returns the bare sentinel instead.
func (r *SettlementStore) nativeAllowanceExhausted(snapshot billing.SettlementSubscription, cycle string, terms billing.NativePaidTerms, cause error) error {
	grant := billing.UserSubscription{
		ID:                snapshot.ID,
		PlanID:            snapshot.PlanID,
		StartsAt:          snapshot.StartsAt,
		ExpiresAt:         snapshot.ExpiresAt,
		DailyWindowStart:  snapshot.DailyWindowStart,
		WeeklyWindowStart: snapshot.WeeklyWindowStart,
		DailyLimitUSD:     snapshot.DailyLimitUSD,
		WeeklyLimitUSD:    snapshot.WeeklyLimitUSD,
		MonthlyLimitUSD:   snapshot.MonthlyLimitUSD,
		DailyUsageUSD:     snapshot.DailyUsageUSD,
		WeeklyUsageUSD:    snapshot.WeeklyUsageUSD,
		MonthlyUsageUSD:   snapshot.MonthlyUsageUSD,
		NativePaidCycleID: &cycle,
		FundingPolicy:     billing.NativeSubscriptionOnlyV1,
		PaidTerms:         terms,
	}
	if refusal := billing.NewNativeAllowanceExhausted(&grant, cause, r.calendar); refusal != nil {
		return refusal
	}
	return cause
}

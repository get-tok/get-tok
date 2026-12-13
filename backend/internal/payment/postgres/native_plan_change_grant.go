package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_plan_change_grant.go grants the verified charge of an immediate upgrade
// by amending the payer's current grant in place, and takes the unused part of it
// back when the charge is refunded or disputed. The extra allowance is the
// allowance difference times Paddle's proration rate; usage, the paid period and
// the paid cycle stay as they are, so work admitted before the upgrade keeps
// settling against the same counter and never sees a second grant.
//
// Each step runs inside the receipt transaction, which already holds the aggregate
// lock, the payer row and the purchase row. The grant row is locked last, as
// admission and settlement lock it after the same payer row, so an admission
// sees the old limit or the new one and never a mix. A plan change row, unique per
// provider transaction and per change_plan request, is written before the grant
// changes: migration 337's guard lets the limit grow by exactly that row's extra,
// and only under a marker naming it, in the transaction that wrote it. A repeated
// delivery finds the row and changes nothing. A withdrawal records its amount on
// the row first and lowers the limit by exactly the extra still unused.

const (
	// nativePlanChangeMarker is the transaction-local setting naming the plan change
	// row whose amendment or withdrawal the paid-grant guard admits.
	nativePlanChangeMarker = "gettok.native_plan_change"
)

// nativePlanChangeAmendment is what one granted upgrade charge writes besides its
// validated amounts: the request that funds it, both plan snapshots and the grant.
type nativePlanChangeAmendment struct {
	financial string                     // Financial scope of the paid transaction.
	key       string                     // Stored change_plan request key.
	source    []byte                     // Snapshot of the plan paid for before.
	target    []byte                     // Snapshot of the requested target plan.
	plan      payment.NativeCatalogOffer // Decoded target the order is created for.
	grant     int64                      // Locked grant of the current paid cycle.
}

// applyPlanChange grants one plan_change completion of a monthly purchase whose
// receipt names its request key. The caller holds the payer and purchase locks.
//
// The fact must match a change_plan request of the purchase that targets its offer,
// was not refused or billed at renewal, and has funded no other charge; a request
// whose host response was lost still counts, because only this purchase's request
// can make the SDK charge it. Its source is the plan paid for now; a source that is
// the target of another upgrade whose charge is not granted yet is held as
// plan_change_awaiting_source, which that charge's receipt replays. A charge already
// granted is checked against the plans its row kept and is applied again without
// change. The proration must end where the current paid cycle and its grant end,
// before any later period is granted; otherwise the fact is held for an operator.
// A granted charge creates a completed
// order for the collected total, its plan change row and the amendment, switches
// the plan paid for now to the target and marks the request succeeded and
// confirmed. credits
// admits Paddle's proration credit for a later upgrade on an upgrade transaction.
func (s *NativeStore) applyPlanChange(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, p *payment.NativePurchase, credits bool) (string, string, error) {
	financial := payment.NativeFinancialScope(message.Scope)
	var owner, key string
	var sourceRaw, targetRaw []byte
	err := tx.QueryRowContext(ctx, `SELECT purchase_id,request_key,source_catalog,target_catalog FROM gettok_native_plan_changes
WHERE financial_scope=$1 AND transaction_ref=$2 FOR UPDATE`, financial, message.Aggregate.ID).Scan(&owner, &key, &sourceRaw, &targetRaw)
	granted := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if granted && owner != p.ID {
		return "held", "paid_cycle_conflict", holdNativeTransaction(ctx, tx, financial, message.Aggregate.ID, message.MessageID)
	}
	if !granted {
		err = tx.QueryRowContext(ctx, `SELECT m.request_key,m.target_catalog FROM gettok_native_management_requests m
WHERE m.purchase_id=$1 AND m.kind='change_plan' AND m.state<>'rejected' AND (m.billing IS NULL OR m.billing='prorated_now')
AND m.target_catalog->'offer'->>'offerId'=$2
AND NOT EXISTS(SELECT 1 FROM gettok_native_plan_changes c WHERE c.purchase_id=m.purchase_id AND c.request_key=m.request_key)
ORDER BY m.created_at DESC,m.request_key DESC LIMIT 1 FOR UPDATE`, p.ID, message.Completion.Offer.OfferID).Scan(&key, &targetRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return "held", "plan_change_unrecorded", nil
		}
		if err != nil {
			return "", "", err
		}
		if sourceRaw, err = json.Marshal(p.PaidPlan()); err != nil {
			return "", "", err
		}
	}
	var source, target payment.NativeCatalogOffer
	if json.Unmarshal(sourceRaw, &source) != nil || json.Unmarshal(targetRaw, &target) != nil {
		return "held", "plan_change_unrecorded", nil
	}
	expected := payment.NativePaymentExpectation{
		UserID: p.UserID, SDKIntentID: p.SDKIntentID, SDKBindingID: p.SDKBindingID,
		ProviderSubscriptionRef: p.ProviderSubscriptionRef, ProrationCredits: credits,
	}
	change, err := payment.ValidateNativePlanChange(message, expected, source, target)
	switch {
	case errors.Is(err, payment.ErrNativePlanChangeUnrecorded) && !granted:
		awaited, err := nativeAwaitedSource(ctx, tx, p.ID, key, message.Completion)
		if err != nil || !awaited {
			return "held", "plan_change_unrecorded", err
		}
		return "held", "plan_change_awaiting_source", nil
	case errors.Is(err, payment.ErrNativePlanChangeUnrecorded):
		return "held", "plan_change_unrecorded", nil
	case errors.Is(err, payment.ErrNativePlanChangeAmountMismatch):
		return "held", "plan_change_amount_mismatch", nil
	case errors.Is(err, payment.ErrNativeEvidenceHeld):
		return "held", "paid_profile_mismatch", nil
	case err != nil:
		return "", "", err
	}
	if adverse, err := nativeTransactionAdverse(ctx, tx, financial, change.TransactionRef); err != nil || adverse {
		if err != nil {
			return "", "", err
		}
		return "held", "adverse_evidence", holdNativeTransaction(ctx, tx, financial, change.TransactionRef, message.MessageID)
	}
	if granted {
		return "applied", "", nil
	}
	// Once the next period is granted, switching the paid plan would contradict the
	// renewal that was already checked against the old one.
	var grant int64
	err = tx.QueryRowContext(ctx, `SELECT g.id FROM gettok_native_paid_cycles c JOIN user_subscriptions g ON g.id=c.grant_id AND g.native_paid_cycle_id=c.id
WHERE c.purchase_id=$1 AND c.financial_scope=$2 AND c.provider_subscription_ref=$3 AND c.ends_at=$4 AND c.starts_at<=$5 AND g.expires_at=c.ends_at
AND NOT EXISTS(SELECT 1 FROM gettok_native_paid_cycles n WHERE n.purchase_id=c.purchase_id AND n.starts_at>=c.ends_at)
FOR UPDATE OF g`, p.ID, financial, change.ProviderSubscriptionRef, change.EndsAt, change.StartsAt).Scan(&grant)
	if errors.Is(err, sql.ErrNoRows) {
		return "held", "plan_change_period_mismatch", nil
	}
	if err != nil {
		return "", "", err
	}
	amendment := nativePlanChangeAmendment{financial: financial, key: key, source: sourceRaw, target: targetRaw, plan: target, grant: grant}
	if err := grantPlanChange(ctx, tx, p, change, amendment); err != nil {
		return "", "", err
	}
	return "applied", "", nil
}

// grantPlanChange writes one verified upgrade charge: its completed order, its plan
// change row, the guarded amendment of the locked grant, the purchase's new paid
// plan and the request's confirmed succeeded state. Any failure rolls back the receipt.
func grantPlanChange(ctx context.Context, tx *sql.Tx, p *payment.NativePurchase, change *payment.NativeValidatedPlanChange, a nativePlanChangeAmendment) error {
	identity, err := json.Marshal([]any{a.financial, "plan_change", change.TransactionRef})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(identity)
	id := hex.EncodeToString(sum[:])
	order, err := createNativeOrder(ctx, tx, p.UserID, a.plan, change.MinorUnits, id, "COMPLETED", change.TransactionRef, &change.EndsAt)
	if err != nil {
		return err
	}
	// Pass JSON text so the explicit JSONB casts decode objects rather than driver bytea values.
	if _, err := tx.ExecContext(ctx, `INSERT INTO gettok_native_plan_changes(id,financial_scope,purchase_id,request_key,grant_id,transaction_ref,order_id,source_catalog,target_catalog,rate,extra_usd)
VALUES($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9::jsonb,$10,$11::numeric)`, id, a.financial, p.ID, a.key, a.grant, change.TransactionRef, order,
		string(a.source), string(a.target), change.Rate, change.ExtraUSD); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config($1,$2,true)`, nativePlanChangeMarker, id); err != nil {
		return err
	}
	// The guard compares the daily and weekly limits with the target rounded to the columns' eight decimals.
	result, err := tx.ExecContext(ctx, `UPDATE user_subscriptions g SET monthly_limit_usd=g.monthly_limit_usd+c.extra_usd,
plan_id=(c.target_catalog->>'planId')::bigint,paid_terms=c.target_catalog->'terms',
daily_limit_usd=round((c.target_catalog->>'dailyLimitUsd')::numeric,8),weekly_limit_usd=round((c.target_catalog->>'weeklyLimitUsd')::numeric,8),
updated_at=clock_timestamp() FROM gettok_native_plan_changes c WHERE c.id=$1 AND g.id=c.grant_id`, id)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return errors.Join(err, payment.ErrNativePurchaseConflict)
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config($1,'',true)`, nativePlanChangeMarker); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET plan_catalog=$2::jsonb,updated_at=clock_timestamp() WHERE id=$1`, p.ID, string(a.target)); err != nil {
		return err
	}
	// A request whose host response was lost now has the outcome the host would have
	// stored for it, and the funded request is confirmed, which ends change_pending.
	outcome := payment.NativePlanChange{State: "succeeded", Billing: "prorated_now"}
	stored, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE gettok_native_management_requests SET state=$3,billing=$4,
result=CASE WHEN state IN ('unknown','pending') THEN $5::jsonb ELSE result END,confirmed_at=COALESCE(confirmed_at,clock_timestamp()),updated_at=clock_timestamp()
WHERE purchase_id=$1 AND request_key=$2 AND state<>'rejected'`, p.ID, a.key, outcome.State, outcome.Billing, string(stored))
	return err
}

// withdrawNativePlanChange takes back the unused extra allowance of every plan
// change the transaction funded and has not been withdrawn yet. The amount is the
// extra, but never more than the limit above usage rounded up to eight decimals,
// so the limit stays at least the usage: max(usage, limit - extra). It is recorded
// on the row first; the guard then admits lowering the locked grant by exactly
// that amount under the row's marker. The caller holds the grant afterwards.
func withdrawNativePlanChange(ctx context.Context, tx *sql.Tx, financial, transaction string) error {
	rows, err := tx.QueryContext(ctx, `SELECT c.id FROM gettok_native_plan_changes c JOIN user_subscriptions g ON g.id=c.grant_id
WHERE c.financial_scope=$1 AND c.transaction_ref=$2 AND c.withdrawn_xact IS NULL ORDER BY c.id FOR UPDATE OF c,g`, financial, transaction)
	if err != nil {
		return err
	}
	var changes []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return errors.Join(err, rows.Close())
		}
		changes = append(changes, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range changes {
		if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_plan_changes c SET
withdrawn_usd=LEAST(c.extra_usd,GREATEST(0::numeric,g.monthly_limit_usd-ceil(g.monthly_usage_usd*100000000)/100000000)),
withdrawn_at=clock_timestamp(),withdrawn_xact=pg_current_xact_id() FROM user_subscriptions g WHERE c.id=$1 AND g.id=c.grant_id`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config($1,$2,true)`, nativePlanChangeMarker, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE user_subscriptions g SET monthly_limit_usd=g.monthly_limit_usd-c.withdrawn_usd,updated_at=clock_timestamp()
FROM gettok_native_plan_changes c WHERE c.id=$1 AND g.id=c.grant_id`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config($1,'',true)`, nativePlanChangeMarker); err != nil {
			return err
		}
	}
	return nil
}

// nativeTransactionAdverse reports whether an earlier receipt of the transaction was
// held as adverse or conflicting, which no later positive fact can clear.
func nativeTransactionAdverse(ctx context.Context, tx *sql.Tx, financial, transaction string) (bool, error) {
	var adverse bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gettok_native_payment_receipts WHERE financial_scope=$1 AND aggregate_type='transaction' AND aggregate_id=$2
AND reason IN ('adverse_evidence','adverse_unfunded','evidence_conflict','paid_cycle_conflict','native_restore_gap'))`, financial, transaction).Scan(&adverse)
	return adverse, err
}

// nativeAwaitedSource reports whether an upgrade charge that does not start from
// the plan paid for now starts from the target of another upgrade request of the
// purchase whose own charge is not granted yet. Paddle may deliver the second
// charge first; once the first is granted, that target is the plan paid for now
// and a replay can grant the second. key is the request the charge matched.
func nativeAwaitedSource(ctx context.Context, tx *sql.Tx, purchaseID, key string, fact *payment.NativeCompletion) (bool, error) {
	if fact == nil || fact.PlanChange == nil || fact.PlanChange.SourceOffer.OfferID == "" {
		return false, nil
	}
	var awaited bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gettok_native_management_requests m
WHERE m.purchase_id=$1 AND m.kind='change_plan' AND m.request_key<>$2 AND m.state<>'rejected' AND (m.billing IS NULL OR m.billing='prorated_now')
AND m.target_catalog->'offer'->>'offerId'=$3
AND NOT EXISTS(SELECT 1 FROM gettok_native_plan_changes c WHERE c.purchase_id=m.purchase_id AND c.request_key=m.request_key))`,
		purchaseID, key, fact.PlanChange.SourceOffer.OfferID).Scan(&awaited)
	return awaited, err
}

// nativeProrationCreditExpected reports whether the approved proration credits on
// a transaction of this purchase are Paddle's credit for a granted upgrade. Only
// then does the credit neither hold the transaction as adverse nor block a later
// revision of its completion; anything else stays adverse and holds it.
//
// The transaction must have paid the source plan of a granted upgrade that was not
// withdrawn: the paid cycle whose grant the upgrade amended, when the upgrade
// started from that cycle's plan, or an earlier upgrade of the same grant whose
// target was the source. A request still unknown or pending funds no credit. The
// credited total, tax included, must not exceed the sum over those upgrades of the
// source price times the rate, scaled by the tax paid on the cycle, by more than one
// minor unit (NativeProrationCreditBound).
func nativeProrationCreditExpected(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, p *payment.NativePurchase) (bool, error) {
	if p == nil || len(message.Flags) != 0 {
		return false, nil
	}
	credited, ok := payment.NativeProrationCreditTotal(message)
	if !ok {
		return false, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.source_catalog->>'expectedMinorUnits',c.rate,pc.minor_units,po.plan_snapshot->>'expectedMinorUnits'
FROM gettok_native_plan_changes c JOIN user_subscriptions g ON g.id=c.grant_id
JOIN gettok_native_paid_cycles pc ON pc.id=g.native_paid_cycle_id JOIN payment_orders po ON po.id=pc.order_id
WHERE c.purchase_id=$1 AND c.financial_scope=$2 AND c.withdrawn_xact IS NULL AND (
(pc.transaction_ref=$3 AND c.source_catalog->'offer'=po.plan_snapshot->'offer') OR
EXISTS(SELECT 1 FROM gettok_native_plan_changes e WHERE e.grant_id=c.grant_id AND e.id<>c.id AND e.transaction_ref=$3
AND e.target_catalog->'offer'=c.source_catalog->'offer'))`, p.ID, payment.NativeFinancialScope(message.Scope), message.Aggregate.ID)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	allowed, upgrades := new(big.Rat), 0
	for rows.Next() {
		var source, rate, collected, cycle sql.NullString
		if err := rows.Scan(&source, &rate, &collected, &cycle); err != nil {
			return false, err
		}
		bound, ok := payment.NativeProrationCreditBound(source.String, rate.String, collected.String, cycle.String)
		if !ok {
			return false, nil
		}
		allowed.Add(allowed, bound)
		upgrades++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	allowed.Add(allowed, big.NewRat(1, 1))
	return upgrades > 0 && new(big.Rat).SetInt(credited).Cmp(allowed) <= 0, nil
}

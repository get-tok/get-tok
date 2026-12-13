package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_plan_change.go stores a recurring payer's change_plan requests in the
// shared management request table, schedules a downgrade on the purchase once
// subscription evidence confirms it, and switches the purchase to that plan when
// the renewal it waits for is granted. Each request keeps the full catalog snapshot
// of its target, written before the payment host is called, so later payment
// evidence can check an upgrade charge or a scheduled plan against exactly what the
// payer asked for.
//
// The management key, the payer-prefixed browser key, identifies one request for
// good: a repeat finds it, another action or target under it is a conflict, and a
// final succeeded or rejected state is never replaced. A host answer only records
// the request's outcome. The pending plan moves only inside an evidence receipt
// transaction, which holds the payer and purchase row locks before it touches a
// request row: a lifecycle observation sets it from the confirmed request's target,
// or clears it when Paddle holds the plan paid for now again, and the renewal at
// the pending plan makes it the plan paid for now in the transaction that grants
// that period. Confirming evidence also marks the request confirmed, which ends
// the change_pending block of the browser view.

// nativePlanChangeColumns reads one management row as a change_plan request.
const nativePlanChangeColumns = `m.request_key,m.kind,COALESCE(m.target_catalog,'null'::jsonb),m.state,
COALESCE(m.billing,''),COALESCE(m.result->>'reason','')`

// scanNativePlanChange decodes one management row selected with nativePlanChangeColumns.
// A missing row is ErrNativePurchaseNotFound; a row of another kind or an undecodable
// target snapshot is ErrNativePurchaseConflict, so the key cannot be reused for it.
func scanNativePlanChange(row nativeScanner) (*payment.NativePlanChangeRequest, error) {
	request := &payment.NativePlanChangeRequest{}
	var kind string
	var target []byte
	err := row.Scan(&request.RequestKey, &kind, &target, &request.State, &request.Billing, &request.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, payment.ErrNativePurchaseNotFound
	}
	if err != nil {
		return nil, err
	}
	if kind != "change_plan" || json.Unmarshal(target, &request.Target) != nil || request.Target.Offer.OfferID == "" {
		return nil, payment.ErrNativePurchaseConflict
	}
	return request, nil
}

// FindPlanChange returns the change_plan request stored under the payer's browser
// key for this purchase. A key never used is ErrNativePurchaseNotFound; a key used
// by a cancellation or payment update is ErrNativePurchaseConflict.
func (s *NativeStore) FindPlanChange(ctx context.Context, p payment.NativePurchase, requestKey string) (*payment.NativePlanChangeRequest, error) {
	if p.Scope != s.scope {
		return nil, payment.ErrNativePurchaseConflict
	}
	return scanNativePlanChange(s.db.QueryRowContext(ctx, `SELECT `+nativePlanChangeColumns+`
FROM gettok_native_management_requests m WHERE m.purchase_id=$1 AND m.request_key=$2`, p.ID, payment.NativeManagementKey(p.UserID, requestKey)))
}

// SavePlanChange stores a change_plan request in state unknown with the target's
// catalog snapshot and returns it, before the caller dispatches it. When the key
// already exists, which a concurrent request with the same key can cause, the
// stored request is returned unchanged; it is ErrNativePurchaseConflict when that
// row is another action or names another target offer.
func (s *NativeStore) SavePlanChange(ctx context.Context, p payment.NativePurchase, requestKey string, target payment.NativeCatalogOffer) (*payment.NativePlanChangeRequest, error) {
	if p.Scope != s.scope {
		return nil, payment.ErrNativePurchaseConflict
	}
	snapshot, err := json.Marshal(target)
	if err != nil {
		return nil, err
	}
	// Pass JSON text so the explicit JSONB cast decodes an object rather than a driver bytea value.
	request, err := scanNativePlanChange(s.db.QueryRowContext(ctx, `INSERT INTO gettok_native_management_requests AS m(purchase_id,request_key,kind,target_catalog)
VALUES($1,$2,'change_plan',$3::jsonb) ON CONFLICT(purchase_id,request_key) DO UPDATE SET request_key=EXCLUDED.request_key
RETURNING `+nativePlanChangeColumns, p.ID, payment.NativeManagementKey(p.UserID, requestKey), string(snapshot)))
	if err != nil {
		return nil, err
	}
	if request.Target.Offer.OfferID != target.Offer.OfferID {
		return nil, payment.ErrNativePurchaseConflict
	}
	return request, nil
}

// DispatchPlanChange counts one host call for the stored change_plan request under
// key, the management key, and reports whether the call may go out: the request is
// still pending or unknown, has been sent fewer than limit times and was created
// less than lifetime ago, by database time. Neither the state nor updated_at
// changes, so counting never extends the change_pending block or the window in
// which a proration credit may wait for this request's charge. A single-row update
// takes no purchase lock, so it cannot wait on an evidence transaction in reverse.
func (s *NativeStore) DispatchPlanChange(ctx context.Context, p payment.NativePurchase, key string, limit int, lifetime time.Duration) (bool, error) {
	if p.Scope != s.scope || limit < 1 || lifetime <= 0 {
		return false, payment.ErrNativePurchaseConflict
	}
	result, err := s.db.ExecContext(ctx, `UPDATE gettok_native_management_requests SET dispatches=dispatches+1
WHERE purchase_id=$1 AND request_key=$2 AND kind='change_plan' AND state IN ('unknown','pending') AND dispatches<$3
AND created_at>clock_timestamp()-make_interval(secs=>$4::double precision)`, p.ID, key, limit, lifetime.Seconds())
	if err != nil {
		return false, err
	}
	counted, err := result.RowsAffected()
	return counted == 1, err
}

// SavePlanChangeResult records a mapped host outcome for a stored change_plan
// request, given its stored management key, and returns the outcome stored for
// that key. A request already succeeded or rejected keeps its state and returns
// it, so a late uncertain retry cannot reopen a request that evidence confirmed
// first, and the caller answers exactly what Current reports for the key.
//
// The purchase row is locked before the request row, the order the evidence
// transaction uses, so the two never wait on each other in reverse and a
// confirmation that commits first is the state read here. A host answer never
// moves the pending plan: Paddle accepting a renewal-time change does not prove
// which price it holds afterwards, so only the confirming evidence schedules it.
func (s *NativeStore) SavePlanChangeResult(ctx context.Context, p payment.NativePurchase, key string, outcome payment.NativePlanChange) (payment.NativePlanChange, error) {
	if p.Scope != s.scope {
		return payment.NativePlanChange{}, payment.ErrNativePurchaseConflict
	}
	result, err := json.Marshal(outcome)
	if err != nil {
		return payment.NativePlanChange{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return payment.NativePlanChange{}, err
	}
	// The request keeps its previous state unless the update below commits.
	defer func() { _ = tx.Rollback() }()
	var purchaseID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM gettok_native_purchases WHERE id=$1 AND user_id=$2 FOR UPDATE`, p.ID, p.UserID).Scan(&purchaseID); err != nil {
		return payment.NativePlanChange{}, nativeManagementCustody(err)
	}
	var stored payment.NativePlanChange
	if err := tx.QueryRowContext(ctx, `SELECT state,COALESCE(billing,''),COALESCE(result->>'reason','') FROM gettok_native_management_requests
WHERE purchase_id=$1 AND request_key=$2 AND kind='change_plan' FOR UPDATE`, p.ID, key).Scan(&stored.State, &stored.Billing, &stored.Reason); err != nil {
		return payment.NativePlanChange{}, nativeManagementCustody(err)
	}
	if stored.State == "succeeded" || stored.State == "rejected" {
		return stored, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_management_requests SET state=$3,billing=NULLIF($4,''),result=$5,updated_at=clock_timestamp()
WHERE purchase_id=$1 AND request_key=$2`, p.ID, key, outcome.State, outcome.Billing, string(result)); err != nil {
		return payment.NativePlanChange{}, err
	}
	return outcome, tx.Commit()
}

// latestPlanChange returns the purchase's most recent change_plan request, or nil
// when it has none. Current attaches it so the payer can retry an uncertain one.
func (s *NativeStore) latestPlanChange(ctx context.Context, purchaseID string) (*payment.NativePlanChangeRequest, error) {
	request, err := scanNativePlanChange(s.db.QueryRowContext(ctx, `SELECT `+nativePlanChangeColumns+`
FROM gettok_native_management_requests m WHERE m.purchase_id=$1 AND m.kind='change_plan'
ORDER BY m.created_at DESC,m.request_key DESC LIMIT 1`, purchaseID))
	if errors.Is(err, payment.ErrNativePurchaseNotFound) {
		return nil, nil
	}
	return request, err
}

// planChangeAwaitingAt returns when the purchase's latest change_plan request that
// was not refused and that no evidence has confirmed yet was last answered, or nil
// when there is none. Current attaches it for the change_pending block.
func (s *NativeStore) planChangeAwaitingAt(ctx context.Context, purchaseID string) (*time.Time, error) {
	var answered sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT max(updated_at) FROM gettok_native_management_requests
WHERE purchase_id=$1 AND kind='change_plan' AND state<>'rejected' AND confirmed_at IS NULL`, purchaseID).Scan(&answered); err != nil || !answered.Valid {
		return nil, err
	}
	return &answered.Time, nil
}

// nativeRecordedPlanChanges returns the purchase's change_plan requests that were
// not refused, oldest first. A lifecycle observation may name any of their target
// offers, because the SDK binding follows a change before or without GetTok's own
// grant, and the latest one for a confirmed target is the request that scheduled
// it. A row whose snapshot cannot be decoded is skipped, so it neither matches nor
// blocks every later observation of the purchase.
func nativeRecordedPlanChanges(ctx context.Context, tx *sql.Tx, purchaseID string) ([]payment.NativePlanChangeRequest, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+nativePlanChangeColumns+` FROM gettok_native_management_requests m
WHERE m.purchase_id=$1 AND m.kind='change_plan' AND m.state<>'rejected' ORDER BY m.created_at,m.request_key`, purchaseID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var requests []payment.NativePlanChangeRequest
	for rows.Next() {
		request, err := scanNativePlanChange(rows)
		if errors.Is(err, payment.ErrNativePurchaseConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		requests = append(requests, *request)
	}
	return requests, rows.Err()
}

// schedulePlanChange applies a renewal-time change that subscription evidence
// confirmed (payment.ScheduleNativePlanChange) to the purchase locked by the
// caller's receipt transaction, and marks the request that asked for it confirmed.
//
// The change counts only when it takes effect where the current paid period ends.
// A change from a period that already renewed has done its work, and one ending
// later belongs to a period whose payment is not granted yet; neither may move the
// pending plan, so both are ignored. A cancel clears the pending plan. Otherwise
// the pending plan becomes the request's stored target snapshot, not the SDK's
// copy of the offer, so the renewal later grants exactly the terms the payer was
// shown. A request still unknown or pending gets the succeeded next_renewal
// outcome the host would have stored, as when its answer was lost.
func schedulePlanChange(ctx context.Context, tx *sql.Tx, p *payment.NativePurchase, schedule *payment.NativePlanSchedule) error {
	if p.PaidUntil == nil || !schedule.EffectiveAt.Equal(*p.PaidUntil) {
		return nil
	}
	if schedule.Cancel {
		if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET pending_catalog=NULL,pending_effective_at=NULL,pending_request_key=NULL,
updated_at=clock_timestamp() WHERE id=$1 AND pending_catalog IS NOT NULL`, p.ID); err != nil {
			return err
		}
	} else {
		result, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases q SET pending_catalog=m.target_catalog,pending_effective_at=$3,
pending_request_key=m.request_key,updated_at=clock_timestamp() FROM gettok_native_management_requests m
WHERE q.id=$1 AND m.purchase_id=q.id AND m.request_key=$2`, p.ID, schedule.RequestKey, schedule.EffectiveAt)
		if err != nil {
			return err
		}
		if changed, err := result.RowsAffected(); err != nil || changed != 1 {
			return errors.Join(err, payment.ErrNativePurchaseConflict)
		}
	}
	if schedule.RequestKey == "" {
		return nil
	}
	stored, err := json.Marshal(payment.NativePlanChange{State: "succeeded", Billing: "next_renewal"})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE gettok_native_management_requests SET state='succeeded',billing='next_renewal',
result=CASE WHEN state IN ('unknown','pending') THEN $3::jsonb ELSE result END,confirmed_at=COALESCE(confirmed_at,clock_timestamp()),updated_at=clock_timestamp()
WHERE purchase_id=$1 AND request_key=$2 AND state<>'rejected' AND billing IS DISTINCT FROM 'prorated_now'`, p.ID, schedule.RequestKey, string(stored))
	return err
}

// cyclePlan returns the catalog plan a paid fact of the purchase must pay for,
// whether the fact applies the pending plan, and a held reason when it pays for no
// plan GetTok expects. The caller holds the payer and purchase locks.
//
// A transaction that already paid a cycle is checked against the plan that cycle's
// order kept, because the purchase may pay for another plan since: a later
// revision of an old period must not be judged, or held, by today's plan. The
// lookup runs only once the purchase pays for another plan than it was bought with.
// A new renewal is judged by payment.NativeRenewalPlan while plan changes are on.
// With them off, and for every other fact, the plan paid for now applies, which is
// the only plan a purchase without plan changes ever has.
func (s *NativeStore) cyclePlan(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, p *payment.NativePurchase) (payment.NativeCatalogOffer, bool, string, error) {
	if p.PlanCatalog != nil {
		var snapshot []byte
		err := tx.QueryRowContext(ctx, `SELECT o.plan_snapshot FROM gettok_native_paid_cycles c JOIN payment_orders o ON o.id=c.order_id
WHERE c.financial_scope=$1 AND c.transaction_ref=$2`, payment.NativeFinancialScope(message.Scope), message.Aggregate.ID).Scan(&snapshot)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return payment.NativeCatalogOffer{}, false, "", err
		}
		if err == nil {
			var kept payment.NativeCatalogOffer
			if json.Unmarshal(snapshot, &kept) != nil {
				return payment.NativeCatalogOffer{}, false, "paid_profile_mismatch", nil
			}
			return kept, false, "", nil
		}
	}
	if !s.planChanges || p.Catalog.Offer.Profile != "monthly" {
		return p.PaidPlan(), false, "", nil
	}
	recorded, err := nativeRecordedPlanChanges(ctx, tx, p.ID)
	if err != nil {
		return payment.NativeCatalogOffer{}, false, "", err
	}
	plan, switches, reason := payment.NativeRenewalPlan(*p, message.Completion, recorded)
	return plan, switches, reason, nil
}

// settlePendingPlan ends the purchase's pending plan once a renewal starting at
// or after its effective time is granted, in that renewal's transaction. When the
// renewal granted the pending plan (switches), that plan becomes the plan paid for
// now, and the update must find it. Otherwise only a renewal granted while plan
// changes were off can get here, at the plan paid for now, and the pending plan it
// passed is dropped as stale rather than offered to the payer for a renewal that
// already happened.
func settlePendingPlan(ctx context.Context, tx *sql.Tx, p *payment.NativePurchase, starts time.Time, switches bool) error {
	result, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET plan_catalog=CASE WHEN $3::boolean THEN pending_catalog ELSE plan_catalog END,
pending_catalog=NULL,pending_effective_at=NULL,pending_request_key=NULL,updated_at=clock_timestamp()
WHERE id=$1 AND pending_effective_at<=$2::timestamptz`, p.ID, starts, switches)
	if err != nil || !switches {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return errors.Join(err, payment.ErrNativePurchaseConflict)
	}
	return nil
}

// nativeManagementCustody turns a missing purchase or request row into the custody
// conflict SaveManagementResult reports, and passes other errors through.
func nativeManagementCustody(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("native management custody: %w", payment.ErrNativePurchaseConflict)
	}
	return err
}

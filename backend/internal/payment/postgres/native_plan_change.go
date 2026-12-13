package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_plan_change.go stores a recurring payer's change_plan requests in the
// shared management request table and schedules a confirmed downgrade on the
// purchase. Each request keeps the full catalog snapshot of its target, written
// before the payment host is called, so later payment evidence can check an
// upgrade charge against exactly what the payer asked for.
//
// The management key, the payer-prefixed browser key, identifies one request for
// good: a repeat finds it, another action or target under it is a conflict, and a
// final succeeded or rejected state is never replaced. Only the first succeeded
// next_renewal result touches the purchase, under its row lock taken before the
// request row, the same order the evidence transaction uses: it sets the pending
// plan, or clears it when the target is the plan paid for now, which cancels a
// scheduled downgrade. No path here changes a grant or allowance.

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

// SavePlanChangeResult records a mapped host outcome for a stored change_plan
// request, given its stored management key. A request already succeeded or
// rejected keeps its state, so a late uncertain retry cannot reopen it.
//
// The purchase row is locked before the request row, the order the evidence
// transaction uses, so the two never wait on each other in reverse. On the first
// succeeded next_renewal outcome the purchase gets the target as its pending plan,
// effective at the end of its latest paid cycle, or loses its pending plan when
// the target is the plan paid for now. The request, its result and that schedule
// commit together or not at all.
func (s *NativeStore) SavePlanChangeResult(ctx context.Context, p payment.NativePurchase, key string, outcome payment.NativePlanChange) error {
	if p.Scope != s.scope {
		return payment.ErrNativePurchaseConflict
	}
	result, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// The request state and the purchase schedule roll back together on any failure below.
	defer func() { _ = tx.Rollback() }()
	var purchaseID, state string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM gettok_native_purchases WHERE id=$1 AND user_id=$2 FOR UPDATE`, p.ID, p.UserID).Scan(&purchaseID); err != nil {
		return nativeManagementCustody(err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT state FROM gettok_native_management_requests
WHERE purchase_id=$1 AND request_key=$2 AND kind='change_plan' FOR UPDATE`, p.ID, key).Scan(&state); err != nil {
		return nativeManagementCustody(err)
	}
	if state == "succeeded" || state == "rejected" {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_management_requests SET state=$3,billing=NULLIF($4,''),result=$5,updated_at=clock_timestamp()
WHERE purchase_id=$1 AND request_key=$2`, p.ID, key, outcome.State, outcome.Billing, string(result)); err != nil {
		return err
	}
	if outcome.State == "succeeded" && outcome.Billing == "next_renewal" {
		// A target equal to the plan paid for now cancels the scheduled downgrade;
		// any other target is the plan the next renewal must charge and grant.
		if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases q SET
pending_catalog=CASE WHEN m.cancels THEN NULL ELSE m.target_catalog END,
pending_effective_at=CASE WHEN m.cancels THEN NULL ELSE (SELECT max(c.ends_at) FROM gettok_native_paid_cycles c WHERE c.purchase_id=q.id) END,
pending_request_key=CASE WHEN m.cancels THEN NULL ELSE m.request_key END,updated_at=clock_timestamp()
FROM (SELECT r.target_catalog,r.request_key,r.target_catalog->'offer'->>'offerId'=COALESCE(o.plan_catalog->'offer'->>'offerId',o.offer->>'offerId') AS cancels
FROM gettok_native_management_requests r JOIN gettok_native_purchases o ON o.id=r.purchase_id WHERE r.purchase_id=$1 AND r.request_key=$2) m
WHERE q.id=$1`, p.ID, key); err != nil {
			return err
		}
	}
	return tx.Commit()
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

// nativeManagementCustody turns a missing purchase or request row into the custody
// conflict SaveManagementResult reports, and passes other errors through.
func nativeManagementCustody(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("native management custody: %w", payment.ErrNativePurchaseConflict)
	}
	return err
}

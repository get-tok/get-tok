package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_early_renewal.go owns the one exception to immutable native grant
// ends. Paddle starts a renewal inside the current paid period when the billing
// date is moved earlier; with proration_billing_mode do_not_bill the full price
// is charged on the new date and nothing is credited, which is the only mode
// qualified for this path. The predecessor grant then ends at the renewal start,
// so the payer never holds two usable allowances for the same time. Accepted
// work keeps settling against the immutable paid cycle. If the successor later
// receives adverse evidence, the predecessor gets its paid end back. Migration
// 334 lets only these two changes through, and only under a transaction-local
// marker naming the grant's cycle.

// nativeGrantEndMarker is the transaction-local setting the paid-grant guard reads.
const nativeGrantEndMarker = "gettok.native_grant_end_cycle"

// nativeEarlyRenewal identifies the locked predecessor grant of an early renewal.
type nativeEarlyRenewal struct {
	grant int64  // Predecessor grant row.
	cycle string // Paid cycle that funded the predecessor grant.
}

// nativeEarlyRenewalPredecessor locks and returns the one grant an early renewal
// may end. It returns nil when the renewal must stay held: it is not a renewal,
// more than one native grant overlaps it, or the overlapping grant belongs to
// another purchase or provider subscription, carries a refund or dispute hold,
// starts at or after the renewal start, or ends at or after the renewal end.
func nativeEarlyRenewalPredecessor(ctx context.Context, tx *sql.Tx, p *payment.NativePurchase, cycle *payment.NativeValidatedCycle, classification string) (*nativeEarlyRenewal, error) {
	if classification != "renewal" || cycle.ProviderSubscriptionRef == "" {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT g.id,g.native_paid_cycle_id,g.starts_at,g.expires_at,g.refund_hold_operation_id IS NOT NULL,c.purchase_id,COALESCE(c.provider_subscription_ref,'')
FROM user_subscriptions g JOIN gettok_native_paid_cycles c ON c.id=g.native_paid_cycle_id
WHERE g.user_id=$1 AND g.native_paid_cycle_id IS NOT NULL AND g.starts_at<$3 AND g.expires_at>$2
ORDER BY g.starts_at LIMIT 2 FOR UPDATE OF g`, p.UserID, cycle.StartsAt, cycle.EndsAt)
	if err != nil {
		return nil, err
	}
	// overlapping describes one native grant that the renewal period intersects.
	type overlapping struct {
		grant      int64     // Grant row identity.
		cycle      string    // Paid cycle that funded the grant.
		start, end time.Time // Grant interval.
		held       bool      // Refund or dispute hold on the grant.
		purchase   string    // Native purchase that funded the grant.
		reference  string    // Provider subscription of that purchase.
	}
	var found []overlapping
	for rows.Next() {
		var item overlapping
		if err := rows.Scan(&item.grant, &item.cycle, &item.start, &item.end, &item.held, &item.purchase, &item.reference); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		found = append(found, item)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if len(found) != 1 {
		return nil, nil
	}
	current := found[0]
	if current.held || current.purchase != p.ID || current.reference != cycle.ProviderSubscriptionRef ||
		!current.start.Before(cycle.StartsAt) || !current.end.Before(cycle.EndsAt) {
		return nil, nil
	}
	return &nativeEarlyRenewal{grant: current.grant, cycle: current.cycle}, nil
}

// nativeSetGrantEnd moves one native grant end under the guard marker. The
// guard accepts only an end bound to a successor paid cycle of the same
// subscription, or a later end inside the grant's own paid cycle that overlaps
// no other usable native grant of the payer. The marker is transaction-local
// and cleared again, so no later statement in the transaction inherits it.
//
// The stored status follows the new end the same way the periodic expiry job
// sets it: an end already reached expires an active or pending grant at once,
// and a restored end still ahead reopens a grant that job already expired.
// Admission and the funding handoff read the status, so without this a refund
// of the renewal would give back paid time the payer still could not use.
func nativeSetGrantEnd(ctx context.Context, tx *sql.Tx, grant int64, cycle string, end time.Time) error {
	if _, err := tx.ExecContext(ctx, `SELECT set_config($1,$2,true)`, nativeGrantEndMarker, cycle); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE user_subscriptions SET expires_at=$2,
status=CASE WHEN status=$3::text AND $2>clock_timestamp() THEN $4::text WHEN status IN ($4::text,$5::text) AND $2<=clock_timestamp() THEN $3::text ELSE status END,
updated_at=clock_timestamp() WHERE id=$1`, grant, end,
		billing.SubscriptionStatusExpired, billing.SubscriptionStatusActive, billing.SubscriptionStatusPending); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `SELECT set_config($1,'',true)`, nativeGrantEndMarker)
	return err
}

// nativeRestorePredecessorEnd runs after the grant funded by one transaction is
// held. If that transaction was an early renewal, the predecessor grant was
// ended at its start; the predecessor now ends at its own paid cycle end again,
// but never past the start of another usable native grant of the payer, so a
// later renewal that is still in good standing keeps the only allowance for its
// period. Grants that were not shortened, or are already restored, are left alone.
func nativeRestorePredecessorEnd(ctx context.Context, tx *sql.Tx, financial, transaction string) error {
	rows, err := tx.QueryContext(ctx, `SELECT g.id,pc.id,g.user_id,g.expires_at,pc.ends_at
FROM gettok_native_paid_cycles sc
JOIN gettok_native_paid_cycles pc ON pc.purchase_id=sc.purchase_id AND pc.provider_subscription_ref=sc.provider_subscription_ref AND pc.id<>sc.id
JOIN user_subscriptions g ON g.id=pc.grant_id AND g.native_paid_cycle_id=pc.id
WHERE sc.financial_scope=$1 AND sc.transaction_ref=$2 AND g.expires_at=sc.starts_at AND g.expires_at<pc.ends_at
ORDER BY g.id FOR UPDATE OF g`, financial, transaction)
	if err != nil {
		return err
	}
	// shortened describes one predecessor grant that ends at the held renewal start.
	type shortened struct {
		grant      int64     // Predecessor grant row.
		cycle      string    // Paid cycle that funded the predecessor grant.
		user       int64     // Payer that owns both grants.
		end, limit time.Time // Current shortened end and original paid end.
	}
	var found []shortened
	for rows.Next() {
		var item shortened
		if err := rows.Scan(&item.grant, &item.cycle, &item.user, &item.end, &item.limit); err != nil {
			return errors.Join(err, rows.Close())
		}
		found = append(found, item)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, item := range found {
		// The same condition as the guard: a usable grant still running at the
		// current end caps the restore at its start, or blocks it entirely.
		var next sql.NullTime
		if err := tx.QueryRowContext(ctx, `SELECT min(starts_at) FROM user_subscriptions
WHERE user_id=$1 AND id<>$2 AND native_paid_cycle_id IS NOT NULL AND refund_hold_operation_id IS NULL AND deleted_at IS NULL
AND expires_at>$3`, item.user, item.grant, item.end).Scan(&next); err != nil {
			return err
		}
		target := item.limit
		if next.Valid && next.Time.Before(target) {
			target = next.Time
		}
		if !target.After(item.end) {
			continue
		}
		if err := nativeSetGrantEnd(ctx, tx, item.grant, item.cycle, target); err != nil {
			return err
		}
	}
	return nil
}

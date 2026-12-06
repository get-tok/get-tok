package postgres

import (
	"context"

	"github.com/TokenFlux/TokenRouter/internal/billing"
)

// native_dispatch.go records possible upstream work before transport dispatch.
// A request rejected during validation or routing can release its unused slot,
// while dispatch evidence retains uncertain network outcomes. Conditional writes
// serialize marking and release on the existing durable admission, preserving
// measured completions. A lost marker response requires the primary record's
// proof before release; an elapsed timeout alone never supplies that proof.
//
// The same row coordinates independently progressing HTTP cleanup and transport
// work. Marking requires accepted, unmeasured custody; release requires that no
// marker or completion exists. Whichever operation commits first prevents the
// conflicting operation from authorizing another outcome. The gateway must use
// this marker before its physical exchange, and recovery keeps measured work
// with the ordinary settlement owner instead of repeating that exchange.

// MarkNativeDispatched admits the first physical exchange for an accepted operation.
// It commits before any bytes reach the provider. A repeated, completed or
// missing admission fails closed and cannot multiply the purchased exposure bound.
// The conditional write shares its row with unused-slot release: whichever
// transition wins prevents the competing transition from authorizing work.
// A database error leaves the caller unable to infer whether the marker committed,
// so dispatch remains refused and the retained primary record decides recovery.
func (r *SettlementStore) MarkNativeDispatched(ctx context.Context, id string) error {
	result, err := r.db.ExecContext(ctx, `UPDATE gettok_native_admissions SET dispatched_at=NOW(),updated_at=NOW() WHERE id=$1 AND state='accepted' AND dispatched_at IS NULL AND completion_command IS NULL`, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return billing.ErrNativeAdmissionInvalid
	}
	return err
}

// AbortNativeUnsent releases a slot only when no possible upstream dispatch exists.
// The caller has joined its request handlers using the shared transport fence.
// The primary record serializes against marking, and retained evidence prevents release.
// A lost marker response can therefore be resolved without trusting a local flag.
// This operation leaves dispatched and measured admissions unchanged, including
// an operation whose completion arrives after its HTTP caller disconnects.
// Repetition is harmless because an already aborted record cannot authorize a
// later transport marker or return to accepted state through this method.
func (r *SettlementStore) AbortNativeUnsent(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE gettok_native_admissions SET state='aborted',reconciliation_ref='no_upstream_dispatch',updated_at=NOW() WHERE id=$1 AND state='accepted' AND dispatched_at IS NULL AND completion_command IS NULL`, id)
	return err
}

// IsNativeGrant identifies paid-profile ownership before an ordinary key uses it.
// Only the authenticated payer's grant is inspected. Its presence is not an
// authorization decision; managed native admission remains necessary for execution.
func (r *SettlementStore) IsNativeGrant(ctx context.Context, userID, grantID int64) (bool, error) {
	var native bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_subscriptions WHERE id=$1 AND user_id=$2 AND (native_paid_cycle_id IS NOT NULL OR funding_policy<>''))`, grantID, userID).Scan(&native)
	return native, err
}

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_lifecycle.go advances retained provider lifecycle observations without
// modifying paid grants. Provider timestamps and SDK publication revisions jointly
// prevent stale status from undoing a newer cancellation. An observation may bind
// an original stream while payment remains pending, but only verified transaction
// evidence can create the native paid allowance for its exact period. With plan
// changes on, a newer observation also schedules or cancels a pending downgrade.

// applyLifecycle commits a monotonic recurring observation while preserving native holds.
// Delayed older versions are retained as observed without changing status. Equal
// versions with conflicting states and regressed SDK revisions remain held instead
// of selecting an arbitrary winner. Future cancellation changes collection only;
// an active observation cannot convert an unpaid purchase into a paid grant.
// The caller holds payer and purchase locks throughout this receipt transaction.
//
// The binding may name the plan paid for now, the pending plan or the target of any
// change_plan request of the purchase that was not refused. With plan changes on, a
// newer observation applies the renewal-time change it confirms
// (payment.ScheduleNativePlanChange) in the same transaction. A malformed
// confirmation schedules nothing and holds the observation for an operator as
// subscription_plan_change_invalid, but its status, cancellation and version still
// apply: the SDK repeats the confirmation in every later observation, which would
// otherwise keep a past_due or canceled subscription looking active.
func (s *NativeStore) applyLifecycle(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, p *payment.NativePurchase) (string, string, error) {
	recorded, err := nativeRecordedPlanChanges(ctx, tx, p.ID)
	if err != nil {
		return "", "", err
	}
	targets := make([]payment.NativeOffer, 0, len(recorded))
	for _, request := range recorded {
		targets = append(targets, request.Target.Offer)
	}
	observation, err := payment.ValidateNativeLifecycle(message, *p, targets...)
	if err != nil {
		return "held", "subscription_binding_mismatch", nil
	}
	version, _ := time.Parse(time.RFC3339Nano, observation.Version)
	if p.SubscriptionVersion != "" {
		previous, err := time.Parse(time.RFC3339Nano, p.SubscriptionVersion)
		if err != nil {
			return "held", "invalid_retained_subscription_version", nil
		}
		if version.Before(previous) {
			return "observed", "older_subscription_observation", nil
		}
		if version.Equal(previous) {
			if p.SubscriptionStatus != observation.State || !nativeSameInstant(p.CancellationEffectiveAt, observation.Cancellation) {
				return "held", "subscription_version_conflict", nil
			}
			return "observed", "repeated_subscription_observation", nil
		}
		if message.Revision <= p.SubscriptionRevision {
			return "held", "subscription_revision_regressed", nil
		}
	}
	invalid := false
	if s.planChanges {
		schedule, err := payment.ScheduleNativePlanChange(message, *p, recorded)
		switch {
		case errors.Is(err, payment.ErrNativeEvidenceHeld):
			// Every later observation lists the same confirmed change, so holding the
			// whole observation would freeze the status too; only the plan waits.
			invalid = true
		case err != nil:
			return "", "", err
		case schedule != nil:
			if err := schedulePlanChange(ctx, tx, p, schedule); err != nil {
				return "", "", err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET sdk_intent_id=COALESCE(sdk_intent_id,$2),sdk_binding_id=COALESCE(sdk_binding_id,$3),
provider_subscription_ref=COALESCE(provider_subscription_ref,$4),subscription_revision=$5,subscription_version=$6,subscription_status=$8,
cancellation_effective_at=$7,state=CASE WHEN state='held' THEN state WHEN $8='canceled' THEN $8
WHEN EXISTS(SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id=gettok_native_purchases.id AND c.grant_id IS NOT NULL) THEN $8 ELSE state END,
updated_at=clock_timestamp() WHERE id=$1`, p.ID, observation.IntentID, observation.BindingID, observation.SubscriptionRef, message.Revision, observation.Version, observation.Cancellation, observation.State)
	if invalid {
		return "held", "subscription_plan_change_invalid", err
	}
	return "observed", "", err
}

// nativeSameInstant compares optional cancellation boundaries without treating absence as an instant.
func nativeSameInstant(left, right *time.Time) bool {
	return left == nil && right == nil || left != nil && right != nil && left.Equal(*right)
}

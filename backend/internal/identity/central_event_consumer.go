package identity

import (
	"context"
	"errors"
	"time"
)

// central_event_consumer.go reconciles one authenticated lifecycle event through
// the existing account-status authority and local identity store. A committed
// inbox floor blocks older login and request observations before the remote
// read starts. The event is complete only after a current validated observation
// and its local projection commit together; the transport acknowledges delivery
// after this method returns successfully.
//
// A lost response can repeat either local transaction. Exact completed receipts
// bypass the status request entirely, preserving their original completion and
// every issued session deadline. Incomplete receipts retain a fixed failure
// category and their already committed floors. Account revisions are global
// transitions, so the consumer always reconciles current state and never fills
// a numeric gap with guessed changes or grants derived from event timestamps.

// CentralEventStatusAuthority reads existing attached account facts without issuing authentication.
type CentralEventStatusAuthority interface {
	// GetAccountStatus returns the configured recipient's complete current
	// observation. The adapter bounds the original request and supplies no human
	// evidence or implicit attachment when the recipient is no longer admitted.
	GetAccountStatus(context.Context, CentralAccountReference) (CentralStatusEvidence, error)
}

// CentralEventConsumer retains event fences and reconciles them through the existing status authority.
type CentralEventConsumer struct {
	authority CentralEventStatusAuthority // existing recipient-scoped status capability
	store     CentralEventStore           // transactional local inbox and projection owner
	policy    CentralConsumerPolicy       // startup-pinned authority and recipient rules
	now       func() time.Time            // actual observation time at each boundary
}

// NewCentralEventConsumer binds one configured recipient to its status and
// persistence owners. Construction performs no I/O; a nil clock uses wall time,
// and callers retain resource ownership and cancellation of each delivery.
func NewCentralEventConsumer(authority CentralEventStatusAuthority, store CentralEventStore, policy CentralConsumerPolicy, now func() time.Time) (*CentralEventConsumer, error) {
	if authority == nil || store == nil || !centralEventConsumer(policy.ConsumerID) ||
		!centralIdentifier(policy.AuthorityIncarnation) || !centralIdentifier(policy.OrdinaryPolicyID) || policy.OrdinaryPolicyVersion == 0 {
		return nil, ErrCentralEvidenceInvalid
	}
	if now == nil {
		now = time.Now
	}
	return &CentralEventConsumer{authority: authority, store: store, policy: policy, now: now}, nil
}

// ConsumeAccountEvent commits the receipt and its non-authorizing floor before
// fetching current status, then completes the same receipt with its projection.
// Success permits the transport to acknowledge this delivery. Cancellation and
// failures preserve earlier commits, while exact completed duplicates return
// without contacting the authority or changing a status observation window.
//
// The status request has its own captured start time and must cover the event's
// revision and both counters. Persistence rechecks newer concurrent floors under
// its account lock. A successful status response cannot reissue human proof,
// extend an existing session, or create local ownership for an unbound account.
// @project-doc docs/operations/shared_identity_deployment.md#ordinary_lifecycle_delivery
func (c *CentralEventConsumer) ConsumeAccountEvent(ctx context.Context, event CentralAccountEvent) error {
	if ctx.Err() != nil {
		return ErrCentralUnavailable
	}
	if err := ValidateCentralAccountEvent(c.policy, event); err != nil {
		return err
	}
	applied, err := c.store.ReceiveAccountEvent(ctx, event)
	if err != nil || applied {
		return err
	}
	// Remote status never holds an account transaction open. A later caller
	// already sees the committed floor even while this bounded read is unavailable.
	startedAt := c.now()
	status, err := c.authority.GetAccountStatus(ctx, event.Account)
	if err == nil {
		err = ValidateCentralStatus(c.policy, status, startedAt, c.now())
	}
	if err == nil && (status.Account != event.Account || status.Revision < event.Revision ||
		status.SecurityEpoch < event.SecurityEpoch || status.AttachmentGeneration < event.AttachmentGeneration) {
		err = ErrCentralEvidenceStale
	}
	if err == nil && ctx.Err() != nil {
		err = ErrCentralUnavailable
	}
	if err == nil {
		err = c.store.CompleteAccountEvent(ctx, event, status)
	}
	if err == nil {
		return nil
	}
	failure := "evidence-invalid"
	if errors.Is(err, ErrCentralUnavailable) || ctx.Err() != nil {
		failure = "unavailable"
	} else if errors.Is(err, ErrCentralConflict) {
		failure = "conflict"
	} else if errors.Is(err, ErrCentralEvidenceStale) {
		failure = "evidence-stale"
	}
	// Failure reporting cannot erase the earlier pending receipt. When storage
	// or cancellation also prevents that report, the original refusal still wins.
	_ = c.store.RecordAccountEventFailure(ctx, event, failure)
	return err
}

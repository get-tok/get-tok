package identity

import (
	"context"
	"time"
)

// central_event.go defines the recipient-scoped account events that invalidate
// older local observations. Event identity and authority come from the admitted
// transport; an occurrence timestamp supplies neither a status lease nor human
// authentication evidence. A product can receive a transition before its first
// local binding exists, so the store retains its minimum counters independently
// of user creation and applies them to every later session commit or publication.
//
// Receipt persistence precedes remote reconciliation. The inbox and its account
// floor commit together, while a complete current status is fetched outside the
// transaction. A second transaction merges that observation and completes the
// same receipt. A completed duplicate needs only a broker acknowledgement, and
// conflicting reuse of an event identifier retains an observable refusal.

const (
	// These values identify the only admitted ordinary lifecycle envelope and
	// its closed event vocabulary; zero and future versions require qualification.
	CentralEventContract           = "identity.account.lifecycle"
	CentralEventVersion     uint32 = 1
	CentralEventAttached           = "account.attached"
	CentralEventEligibility        = "account.eligibility-changed"
	// PostgreSQL stores event counters as positive signed bigints, preserving
	// the same lossless range used by the producer and generated wire contract.
	centralEventMaximumCounter uint64 = 1<<63 - 1
)

// CentralAccountEvent carries an immutable transition without granting a product session.
type CentralAccountEvent struct {
	EventID    string                  // immutable producer event identifier
	Contract   string                  // exact admitted contract name
	Version    uint32                  // admitted envelope schema version
	Account    CentralAccountReference // immutable authority account reference
	ConsumerID string                  // authenticated product recipient identifier
	Kind       string                  // admitted account transition kind
	// Revision, SecurityEpoch and AttachmentGeneration are lower bounds for
	// subsequent complete observations. They never replace counters frozen into
	// issued sessions, and revision need not be contiguous for this recipient.
	Revision             uint64    // minimum account observation revision
	SecurityEpoch        uint64    // minimum account security epoch
	AttachmentGeneration uint64    // minimum recipient attachment generation
	OccurredAt           time.Time // producer occurrence time in milliseconds
}

// CentralEventStore retains delivery identity and fences before completing status reconciliation.
type CentralEventStore interface {
	// ReceiveAccountEvent commits the exact inbox identity and an account floor
	// before returning. The floor survives without a local binding and serializes
	// with registration and session publication. True means this exact receipt
	// already completed; callers must not fetch another status observation for it.
	// Different contents under the same event ID retain a conflict and fail.
	ReceiveAccountEvent(context.Context, CentralAccountEvent) (bool, error)
	// CompleteAccountEvent merges validated current status with an existing
	// binding and marks the same receipt applied in one transaction. It rechecks
	// every durable account floor because another delivery can commit while the
	// network request is pending. It creates no user and changes no issued proof.
	CompleteAccountEvent(context.Context, CentralAccountEvent, CentralStatusEvidence) error
	// RecordAccountEventFailure retains a fixed failure category on an unfinished
	// receipt. It cannot complete delivery or remove the account floor; cancellation
	// or storage failure may leave the earlier pending receipt as the evidence.
	RecordAccountEventFailure(context.Context, CentralAccountEvent, string) error
}

// ValidateCentralAccountEvent rejects foreign or unsupported transition facts before persistence.
// Configured authority and recipient are trusted inputs. Valid occurrence times
// describe history only and do not establish permission or freshness.
func ValidateCentralAccountEvent(policy CentralConsumerPolicy, event CentralAccountEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	if event.Account.AuthorityIncarnation != policy.AuthorityIncarnation || event.ConsumerID != policy.ConsumerID {
		return ErrCentralEvidenceInvalid
	}
	return nil
}

// Validate checks the lossless shape of one event without authenticating its
// producer or recipient. Persistence repeats these checks at its public port;
// the consuming application separately compares the trusted configured scope.
func (event CentralAccountEvent) Validate() error {
	if event.Contract != CentralEventContract || event.Version != CentralEventVersion ||
		!centralEventUUID(event.EventID) || !centralEventUUID(event.Account.AccountID) ||
		!centralIdentifier(event.Account.AuthorityIncarnation) || len(event.Account.AuthorityIncarnation) > 256 ||
		!centralEventConsumer(event.ConsumerID) ||
		(event.Kind != CentralEventAttached && event.Kind != CentralEventEligibility) {
		return ErrCentralEvidenceInvalid
	}
	if event.Revision == 0 || event.Revision > centralEventMaximumCounter ||
		event.SecurityEpoch == 0 || event.SecurityEpoch > centralEventMaximumCounter ||
		event.AttachmentGeneration == 0 || event.AttachmentGeneration > centralEventMaximumCounter {
		return ErrCentralEvidenceInvalid
	}
	// Millisecond precision is the producer's persisted contract. Restricting the
	// protobuf timestamp range prevents alternate representations of one receipt.
	if event.OccurredAt.IsZero() || event.OccurredAt.UnixMilli() <= 0 ||
		event.OccurredAt.Year() > 9999 || event.OccurredAt.Nanosecond()%int(time.Millisecond) != 0 {
		return ErrCentralEvidenceInvalid
	}
	return nil
}

// centralEventUUID checks the canonical lower-case UUID shape used by event and account IDs.
func centralEventUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, char := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if char != '-' {
				return false
			}
			continue
		}
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return value[14] >= '1' && value[14] <= '8' &&
		(value[19] == '8' || value[19] == '9' || value[19] == 'a' || value[19] == 'b')
}

// centralEventConsumer checks the producer's bounded recipient identifier syntax before comparison.
func centralEventConsumer(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for index, char := range value {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' {
			continue
		}
		if index == 0 || char != '.' && char != '_' && char != '-' {
			return false
		}
	}
	return true
}

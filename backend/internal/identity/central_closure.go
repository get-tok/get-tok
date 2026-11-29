package identity

import "context"

// central_closure.go defines terminal account references and the local
// persistence capability used before acknowledging a product cleanup
// obligation. These values carry no local user ownership or erasure guarantee;
// callers supply authenticated recipient-scoped authority and retain a repair
// outcome until the product's outstanding effects have been settled.

const (
	// CentralClosureManifestVersion identifies the captured participant contract
	// accepted by the qualified terminal-purpose transport and local fence owner.
	CentralClosureManifestVersion uint32 = 1
	// centralClosureMaximumCounter keeps lossless protocol counters inside the
	// positive signed-bigint range used by both participating PostgreSQL stores.
	centralClosureMaximumCounter uint64 = 1<<63 - 1
)

// CentralClosureReference identifies one immutable closure and its captured product participant.
type CentralClosureReference struct {
	Account CentralAccountReference // exact closed authority account
	// ClosureRevision and ParticipantGeneration identify the captured operation
	// together. Neither value can change on replay, and a larger delivery value
	// cannot reopen the already closed account or replace its original fence.
	ClosureRevision       uint64 // original account closure revision
	ParticipantGeneration uint64 // captured product participation generation
	ManifestVersion       uint32 // captured participant contract version
}

// CentralClosureStore persists terminal account fences through the existing identity owner.
type CentralClosureStore interface {
	// RecordClosure commits a durable account admission fence and withdraws
	// existing central sessions before returning success. It serializes with
	// first registration, preserves local user ownership, and rejects a different
	// tuple for an already closed account. An absent binding still requires a
	// fence without creating a user; exact replay preserves the first fence.
	//
	// Success establishes only the local authentication boundary. The caller
	// must separately settle product effects before asserting physical erasure
	// or historical absence, and a lost response requires the exact same retry.
	RecordClosure(context.Context, CentralClosureReference) error
}

// ValidateCentralClosure rejects malformed references and unsupported terminal
// manifest facts before persistence begins. Counters must be positive
// PostgreSQL signed-bigint values; validation supplies neither authenticated
// authority nor evidence that product cleanup has finished.
func ValidateCentralClosure(reference CentralClosureReference) error {
	if !centralIdentifier(reference.Account.AccountID) || !centralIdentifier(reference.Account.AuthorityIncarnation) ||
		reference.ClosureRevision == 0 || reference.ClosureRevision > centralClosureMaximumCounter ||
		reference.ParticipantGeneration == 0 || reference.ParticipantGeneration > centralClosureMaximumCounter ||
		reference.ManifestVersion != CentralClosureManifestVersion {
		return ErrCentralEvidenceInvalid
	}
	return nil
}

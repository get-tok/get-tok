package provider

import (
	"testing"
	"time"

	identityv1 "github.com/agent-teams-ai/identity/packages/contracts/gen/go/identity/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_event_wire_test.go checks the generated lifecycle envelope before
// its bytes can reach durable receipt storage. Unknown contracts, recipient
// changes, timestamp ambiguity and counter overflow must remain explicit
// refusals even when ordinary protobuf decoding itself would accept them.

// centralLifecycleWire returns a historical event without a status lease or admission.
func centralLifecycleWire() *identityv1.AccountLifecycleEvent {
	return &identityv1.AccountLifecycleEvent{
		ContractName: identity.CentralEventContract, ContractVersion: 1,
		EventId:    "019acf27-a591-7000-8000-000000000002",
		Account:    &identityv1.AccountReference{AccountId: "019acf27-a591-7000-8000-000000000001", AuthorityIncarnation: "authority-test"},
		ConsumerId: "gettok", Kind: identityv1.AccountLifecycleEventKind_ACCOUNT_LIFECYCLE_EVENT_KIND_ELIGIBILITY_CHANGED,
		AccountRevision: 9_007_199_254_740_997, SecurityEpoch: 9_007_199_254_740_993, AttachmentGeneration: 9_007_199_254_740_995,
		OccurredAt: timestamppb.New(time.UnixMilli(1_790_000_000_123)),
	}
}

// TestCentralLifecycleWireRejectsUnsupportedScope exercises actual protobuf
// marshal/unmarshal while independently fixing the admitted product scope.
// Historical event time remains historical; no missing wire value is repaired.
func TestCentralLifecycleWireRejectsUnsupportedScope(t *testing.T) {
	options := CentralEventBrokerOptions{ConsumerID: "gettok", AuthorityIncarnation: "authority-test"}
	encoded, err := proto.Marshal(centralLifecycleWire())
	require.NoError(t, err)
	event, err := centralAccountEvent(encoded, options)
	require.NoError(t, err)
	require.Equal(t, uint64(9_007_199_254_740_997), event.Revision)
	require.Equal(t, uint64(9_007_199_254_740_993), event.SecurityEpoch)
	require.Equal(t, uint64(9_007_199_254_740_995), event.AttachmentGeneration)
	require.Equal(t, int64(1_790_000_000_123), event.OccurredAt.UnixMilli())
	for _, row := range []struct {
		name   string                                  // rejected envelope mutation
		mutate func(*identityv1.AccountLifecycleEvent) // exact unsupported wire fact
	}{
		{"unknown contract", func(v *identityv1.AccountLifecycleEvent) { v.ContractName = "another.contract" }},
		{"unknown version", func(v *identityv1.AccountLifecycleEvent) { v.ContractVersion = 2 }},
		{"missing event identity", func(v *identityv1.AccountLifecycleEvent) { v.EventId = "" }},
		{"noncanonical event identity", func(v *identityv1.AccountLifecycleEvent) { v.EventId = "019ACF27-A591-7000-8000-000000000002" }},
		{"missing account", func(v *identityv1.AccountLifecycleEvent) { v.Account = nil }},
		{"foreign recipient", func(v *identityv1.AccountLifecycleEvent) { v.ConsumerId = "other" }},
		{"foreign incarnation", func(v *identityv1.AccountLifecycleEvent) { v.Account.AuthorityIncarnation = "restored-authority" }},
		{"unknown kind", func(v *identityv1.AccountLifecycleEvent) { v.Kind = 99 }},
		{"missing kind", func(v *identityv1.AccountLifecycleEvent) { v.Kind = 0 }},
		{"zero floor", func(v *identityv1.AccountLifecycleEvent) { v.SecurityEpoch = 0 }},
		{"overflow", func(v *identityv1.AccountLifecycleEvent) { v.AccountRevision = 1 << 63 }},
		{"missing occurrence", func(v *identityv1.AccountLifecycleEvent) { v.OccurredAt = nil }},
		{"submillisecond occurrence", func(v *identityv1.AccountLifecycleEvent) { v.OccurredAt.Nanos++ }},
		{"unknown field", func(v *identityv1.AccountLifecycleEvent) { v.ProtoReflect().SetUnknown([]byte{0x58, 0x01}) }},
		{"unknown account field", func(v *identityv1.AccountLifecycleEvent) { v.Account.ProtoReflect().SetUnknown([]byte{0x18, 0x01}) }},
		{"unknown timestamp field", func(v *identityv1.AccountLifecycleEvent) { v.OccurredAt.ProtoReflect().SetUnknown([]byte{0x18, 0x01}) }},
	} {
		t.Run(row.name, func(t *testing.T) {
			value := centralLifecycleWire()
			row.mutate(value)
			encoded, err := proto.Marshal(value)
			require.NoError(t, err)
			_, err = centralAccountEvent(encoded, options)
			require.ErrorIs(t, err, identity.ErrCentralEvidenceInvalid)
		})
	}
	_, err = centralAccountEvent(make([]byte, centralEventMaximumWireBytes+1), options)
	require.ErrorIs(t, err, identity.ErrCentralEvidenceInvalid)
	_, err = centralAccountEvent(nil, options)
	require.ErrorIs(t, err, identity.ErrCentralEvidenceInvalid)
}

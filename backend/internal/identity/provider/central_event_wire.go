package provider

import (
	"net/url"
	"regexp"
	"strings"

	identityv1 "github.com/agent-teams-ai/identity/packages/contracts/gen/go/identity/v1"
	"google.golang.org/protobuf/proto"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_event_wire.go decodes the bounded public lifecycle envelope at the
// broker boundary. Configuration fixes the expected recipient and authority
// incarnation before any message is read. Wire data cannot choose another
// subject, connection, consumer or policy, and malformed defaults never become
// an implicit attachment or a current account observation.
//
// The ordinary event carries immutable transition facts only. Its occurrence
// timestamp is historical, while current status comes from the separately
// authenticated read-only RPC outside the receipt transaction. The decoder
// rejects unknown versions, enum values and fields before persistence so a
// future protocol needs explicit qualification. Canonical event identity then
// lets the durable store distinguish exact replay from conflicting reuse.

var (
	centralEventRecipientPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	centralEventStreamPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	centralEventDurablePattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	centralEventUserPattern      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

// CentralEventBrokerOptions pins one trusted endpoint and its exact durable recipient.
type CentralEventBrokerOptions struct {
	ServerURL            string // exact authenticated broker endpoint
	User                 string // dedicated product broker username
	Password             string // separate server-held broker credential
	Stream               string // preprovisioned recipient stream name
	Durable              string // preprovisioned persistent consumer name
	ConsumerID           string // configured product recipient identifier
	AuthorityIncarnation string // admitted immutable authority continuity
	TestLoopback         bool   // existing explicit loopback TEST profile
}

// Validate rejects incomplete or broad broker scope before network admission.
// Production uses verified TLS and separate credentials; plain NATS is accepted
// only for literal loopback addresses in the existing explicit TEST profile.
func (o CentralEventBrokerOptions) Validate() error {
	endpoint, err := url.Parse(o.ServerURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" ||
		endpoint.ForceQuery || endpoint.Fragment != "" || endpoint.Opaque != "" || endpoint.RawPath != "" ||
		endpoint.Path != "" || len(o.ServerURL) > 512 || strings.Contains(o.ServerURL, ",") {
		return identity.ErrCentralEvidenceInvalid
	}
	loopback := endpoint.Hostname() == "127.0.0.1" || endpoint.Hostname() == "::1"
	if o.TestLoopback && !loopback || endpoint.Scheme != "tls" && (!o.TestLoopback || !loopback || endpoint.Scheme != "nats") {
		return identity.ErrCentralEvidenceInvalid
	}
	if !centralEventRecipientPattern.MatchString(o.ConsumerID) || !centralEventStreamPattern.MatchString(o.Stream) ||
		!centralEventDurablePattern.MatchString(o.Durable) || !centralEventUserPattern.MatchString(o.User) ||
		o.Password == "" || len(o.Password) > 1024 || strings.ContainsAny(o.Password, "\r\n\x00") ||
		o.AuthorityIncarnation == "" || len(o.AuthorityIncarnation) > 256 || strings.ContainsAny(o.AuthorityIncarnation, " \t\r\n\x00") {
		return identity.ErrCentralEvidenceInvalid
	}
	return nil
}

// subject derives the sole allowed delivery subject from trusted recipient configuration.
func (o CentralEventBrokerOptions) subject() string { return "identity.lifecycle.v1." + o.ConsumerID }

// centralAccountEvent decodes one complete generated envelope without supplying
// missing evidence or accepting future protocol fields. The application repeats
// configured scope checks before persistence; occurrence time never supplies freshness.
func centralAccountEvent(data []byte, options CentralEventBrokerOptions) (identity.CentralAccountEvent, error) {
	var value identityv1.AccountLifecycleEvent
	if len(data) == 0 || len(data) > centralEventMaximumWireBytes || proto.Unmarshal(data, &value) != nil ||
		len(value.ProtoReflect().GetUnknown()) != 0 || value.Account == nil || value.OccurredAt == nil ||
		len(value.Account.ProtoReflect().GetUnknown()) != 0 || len(value.OccurredAt.ProtoReflect().GetUnknown()) != 0 {
		return identity.CentralAccountEvent{}, identity.ErrCentralEvidenceInvalid
	}
	event := identity.CentralAccountEvent{
		EventID: value.EventId, Contract: value.ContractName, Version: value.ContractVersion,
		Account:    identity.CentralAccountReference{AccountID: value.Account.AccountId, AuthorityIncarnation: value.Account.AuthorityIncarnation},
		ConsumerID: value.ConsumerId, Revision: value.AccountRevision, SecurityEpoch: value.SecurityEpoch, AttachmentGeneration: value.AttachmentGeneration,
	}
	switch value.Kind {
	case identityv1.AccountLifecycleEventKind_ACCOUNT_LIFECYCLE_EVENT_KIND_ATTACHED:
		event.Kind = identity.CentralEventAttached
	case identityv1.AccountLifecycleEventKind_ACCOUNT_LIFECYCLE_EVENT_KIND_ELIGIBILITY_CHANGED:
		event.Kind = identity.CentralEventEligibility
	default:
		return identity.CentralAccountEvent{}, identity.ErrCentralEvidenceInvalid
	}
	var err error
	event.OccurredAt, err = centralTimestamp(value.OccurredAt, true)
	if err != nil || event.Validate() != nil || event.ConsumerID != options.ConsumerID ||
		event.Account.AuthorityIncarnation != options.AuthorityIncarnation {
		return identity.CentralAccountEvent{}, identity.ErrCentralEvidenceInvalid
	}
	return event, nil
}

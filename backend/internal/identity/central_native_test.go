package identity

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// central_native_test.go verifies that native delegation uses the existing
// central human-proof owner rather than a central-user blacklist or an ordinary
// login bypass. The authority and storage probes supply independent immutable
// session facts and current status; CentralFlow performs its production proof
// checks. PostgreSQL coverage separately verifies current durable floors and
// revocation under the financial transaction's lock order.
//
// The qualified positive case is an explicit synthetic policy, never a change
// to deployment configuration. An ordinary configured provider session still
// cannot create or recover recipient authority. A fresh account observation
// cannot renew the authentication timestamp, and losing current authority does
// not cause a fallback to the local account's password fingerprint.

// nativeCentralProbe supplies independent account, session and status facts.
type nativeCentralProbe struct {
	CentralSessionStore                            // unused persistence operations remain unavailable
	CentralIdentityAuthority                       // unused authority mutations remain unavailable
	user                     *User                 // original unchanged local account
	session                  CentralSession        // immutable human-session issuance
	status                   CentralStatusEvidence // current source observation
}

func (p *nativeCentralProbe) GetByID(context.Context, int64) (*User, error) { return p.user, nil }
func (p *nativeCentralProbe) ReadSession(context.Context, string) (CentralSession, error) {
	return p.session, nil
}

func (p *nativeCentralProbe) GetAccountStatus(context.Context, CentralAccountReference) (CentralStatusEvidence, error) {
	return p.status, nil
}

func (p *nativeCentralProbe) PublishAndRead(context.Context, string, CentralStatusEvidence) (CentralSession, CentralStatusEvidence, *User, error) {
	return p.session, p.status, p.user, nil
}

// TestNativeCentralProofParity verifies actual owner checks for delegated use.
// The same account and grant first succeed with explicitly qualified continuity,
// then fail independently on insufficient policy, old factor age, account
// suspension and local logout. The native service's ordinary account check
// remains separate from its sensitive recipient check. This distinction proves
// that an earlier approval cannot supply sensitive replay authority forever,
// while retaining the configured ordinary login behavior for permitted reads.
func TestNativeCentralProofParity(t *testing.T) {
	policy, session, status, now := centralFixture()
	session.Digest = NativeDigest("synthetic-native-central-proof")
	session.Admission.Profile = CentralProfileIndependentContinuity
	session.Admission.PolicyID = "synthetic-sensitive"
	session.Admission.AuthenticatedAt = now.Add(-time.Minute)
	policy.ContinuityPolicyID, policy.ContinuityPolicyVersion = session.Admission.PolicyID, 1
	probe := &nativeCentralProbe{user: &User{ID: session.LocalUserID, Status: "active", CentralManaged: true}, session: session, status: status}
	flow := &CentralFlow{Options: CentralLoginOptions{Policy: policy}, Store: probe, Authority: probe, Now: func() time.Time { return now }}
	service := &NativeClientService{users: probe, central: flow}
	connection := NativeConnection{AccountID: "42", CentralSessionID: session.Digest}
	require.NoError(t, service.checkAccountAccess(t.Context(), connection, CentralAccessSensitive))
	probe.session.Admission.AuthenticatedAt = now.Add(-6 * time.Minute)
	require.NoError(t, service.checkAccount(t.Context(), connection))
	require.ErrorIs(t, service.checkAccountAccess(t.Context(), connection, CentralAccessSensitive), ErrCentralProofRequired)
	_, replayErr := service.EnsureRecipient(t.Context(), connection, strings.Repeat("b", 32), NativeRecipientRequest{OperationID: strings.Repeat("o", 32)})
	require.ErrorIs(t, replayErr, ErrCentralProofRequired, "recipient replay checks sensitive proof before reading a retained result")
	probe.session = session
	flow.Options.Policy.ContinuityPolicyID = ""
	require.ErrorIs(t, service.checkAccountAccess(t.Context(), connection, CentralAccessSensitive), ErrCentralProofRequired, "an unqualified configured policy stays unavailable")
	flow.Options.Policy = policy
	probe.status.Eligibility = CentralEligibilitySuspended
	require.ErrorIs(t, service.checkAccount(t.Context(), connection), ErrCentralAccountInactive)
	probe.status = status
	probe.session.RevokedAt = &now
	require.ErrorIs(t, service.checkAccount(t.Context(), connection), ErrCentralSessionExpired)
	probe.session = session
	connection.CentralSessionID = ""
	require.ErrorIs(t, service.checkAccount(t.Context(), connection), ErrCentralProofRequired, "a pre-migration legacy grant cannot become central authority")
}

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// central_login_test.go checks provider selection and callback decisions before
// local session persistence. Begin must retain the configured broker allowlist
// and browser transaction protections. Provider and storage probes supply explicit
// verified facts while Finish chooses the local deadline and creation artifacts.
// Real PostgreSQL tests separately verify atomic ownership and the equality of
// persisted timestamp and JSON representations.

// centralLoginProbe retains observations from one login initiation or callback test.
type centralLoginProbe struct {
	CentralSessionStore                              // unused storage operations remain unavailable
	OIDCOAuthClient                                  // unused provider operations remain unavailable
	CentralIdentityAuthority                         // unused authority operations remain unavailable
	transaction              CentralLoginTransaction // prepared browser transaction facts
	claims                   OIDCVerifiedClaims      // independently supplied signed claims
	resolution               CentralResolution       // independently supplied authority observations
	bound                    bool                    // exact binding preflight result
	bindingErr               error                   // preflight persistence failure category
	commitErr                error                   // final authoritative commit rejection
	checkedBinding           bool                    // whether callback checked ownership
	completion               *CentralLoginCompletion // attempted immutable persistence input

	saved *CentralLoginTransaction // captured newly initiated browser transaction
}

// centralRegistrationSettings requires invitations for every new account in these tests.
type centralRegistrationSettings struct {
	AuthSettings // unrelated policy reads remain unavailable
}

// TestCentralBeginKeepsConfiguredProviderSelection starts login with default and
// explicit broker lists. Accepted hints must retain the fixed OIDC destination
// and transaction protections, while unadvertised aliases fail before storage.
func TestCentralBeginKeepsConfiguredProviderSelection(t *testing.T) {
	for _, row := range []struct {
		name      string   // isolated broker selection scenario
		providers []string // configured broker alias allowlist
		provider  string   // browser-selected broker alias
		rejected  bool     // expected refusal before persistence
	}{
		{"github", []string{"github", "google"}, "github", false},
		{"google", []string{"github", "google"}, "google", false},
		{"provider chooser", []string{"github", "google"}, "", false},
		{"gitlab override", []string{"gitlab"}, "gitlab", false},
		{"google absent from override", []string{"gitlab"}, "google", true},
		{"unknown provider", []string{"github", "google"}, "unconfigured", true},
	} {
		t.Run(row.name, func(t *testing.T) {
			flow, probe, _, _, _ := centralLoginFixture(t, CentralIntentLogin)
			flow.Options.Providers = row.providers
			flow.Options.OIDC.AuthorizeURL = "https://identity.example.test/realms/test/protocol/openid-connect/auth"
			flow.Options.OIDC.RedirectURL = "https://gettok.example.test/api/v1/auth/central/callback"

			result, err := flow.Begin(t.Context(), CentralIntentLogin, row.provider, "", nil)
			if row.rejected {
				require.ErrorIs(t, err, ErrCentralEvidenceInvalid)
				require.Nil(t, probe.saved)
				require.Empty(t, result.AuthorizationURL)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, probe.saved)
			authorize, err := url.Parse(result.AuthorizationURL)
			require.NoError(t, err)
			require.Equal(t, "https", authorize.Scheme)
			require.Equal(t, "identity.example.test", authorize.Host)
			require.Equal(t, "/realms/test/protocol/openid-connect/auth", authorize.Path)
			query := authorize.Query()
			if row.provider == "" {
				require.NotContains(t, query, "kc_idp_hint")
			} else {
				require.Equal(t, []string{row.provider}, query["kc_idp_hint"])
			}
			require.Equal(t, flow.Options.OIDC.ClientID, query.Get("client_id"))
			require.Equal(t, flow.Options.OIDC.RedirectURL, query.Get("redirect_uri"))
			require.Equal(t, "code", query.Get("response_type"))
			require.Equal(t, "openid email profile", query.Get("scope"))
			require.Equal(t, "S256", query.Get("code_challenge_method"))
			require.NotEmpty(t, query.Get("code_challenge"))
			require.NotEmpty(t, query.Get("nonce"))
			require.Len(t, query.Get("state"), 64)
			require.Len(t, result.BrowserSecret, 64)
			require.Equal(t, CentralSecretDigest(query.Get("state")), probe.saved.StateDigest)
			require.Equal(t, CentralSecretDigest(result.BrowserSecret), probe.saved.BrowserDigest)
		})
	}
}

// TestCentralFinishFloorsOnlyLocalExpiry supplies sub-microsecond authority and
// token bounds. The chosen local expiry must round down while raw admission
// remains unchanged, including rejection when flooring exhausts the usable window.
func TestCentralFinishFloorsOnlyLocalExpiry(t *testing.T) {
	for _, row := range []struct {
		name      string        // isolated deadline selection scenario
		admission time.Duration // original authority deadline offset
		token     time.Duration // original signed token deadline offset
		want      time.Duration // expected persisted local deadline
		err       error         // expected admission failure category
	}{
		{"authority minimum", 4*time.Minute + 999*time.Nanosecond, 10 * time.Minute, 4 * time.Minute, nil},
		{"token minimum", 4*time.Minute + 999*time.Nanosecond, 2*time.Minute + 567*time.Nanosecond, 2 * time.Minute, nil},
		{"local minimum", 6*time.Minute + 999*time.Nanosecond, 10 * time.Minute, CentralAdmissionBudget, nil},
		{"floor exhausts clock margin", CentralClockUncertainty + 999*time.Nanosecond, 10 * time.Minute, 0, ErrCentralSessionExpired},
	} {
		t.Run(row.name, func(t *testing.T) {
			flow, probe, state, browser, now := centralLoginFixture(t, CentralIntentLogin)
			probe.resolution.Admission.ValidUntil = now.Add(row.admission)
			probe.claims.ExpiresAt = now.Add(row.token)
			originalAdmission := probe.resolution.Admission

			result, err := flow.Finish(t.Context(), state, browser, "single-use-provider-code")
			if row.err != nil {
				require.ErrorIs(t, err, row.err)
				require.Nil(t, probe.completion, "an unusable window must fail before persistence")
				return
			}
			require.NoError(t, err)
			require.NotNil(t, probe.completion)
			require.Equal(t, now.Add(row.want), result.Session.ExpiresAt)
			require.Equal(t, result.Session.ExpiresAt, probe.completion.Session.ExpiresAt)
			require.Equal(t, originalAdmission, result.Session.Admission)
			require.False(t, result.Session.ExpiresAt.After(originalAdmission.ValidUntil))
			require.False(t, result.Session.ExpiresAt.After(probe.claims.ExpiresAt))
		})
	}
}

// TestCentralRegistrationRetriesExactBinding models a lost successful callback
// response. Only an existing exact binding can bypass creation requirements, and
// a later authoritative commit rejection must still prevent a browser session.
func TestCentralRegistrationRetriesExactBinding(t *testing.T) {
	for _, row := range []struct {
		name       string // isolated registration retry scenario
		bound      bool   // preflight observes exact ownership
		bindingErr error  // preflight refusal or unavailable storage
		commitErr  error  // authoritative transaction refusal after preflight
		want       error  // expected callback failure category
	}{
		{name: "existing binding", bound: true},
		{name: "new account still needs invitation", want: ErrOAuthInvitationRequired},
		{name: "different provider identity", bindingErr: ErrCentralConflict, want: ErrCentralConflict},
		{name: "binding read unavailable", bindingErr: ErrCentralUnavailable, want: ErrCentralUnavailable},
		{name: "binding disappeared before commit", bound: true, commitErr: ErrCentralEvidenceInvalid, want: ErrCentralEvidenceInvalid},
	} {
		t.Run(row.name, func(t *testing.T) {
			flow, probe, state, browser, _ := centralLoginFixture(t, CentralIntentRegister)
			probe.bound, probe.bindingErr, probe.commitErr = row.bound, row.bindingErr, row.commitErr
			flow.Auth = &AuthService{AuthDependencies: &AuthDependencies{Settings: &centralRegistrationSettings{}}}
			defaultReads := 0
			flow.SignupDefaults = func(context.Context) (*AuthSourceDefaultSettings, error) {
				defaultReads++
				return &AuthSourceDefaultSettings{}, nil
			}
			result, err := flow.Finish(t.Context(), state, browser, "single-use-provider-code")
			require.True(t, probe.checkedBinding)
			if row.want != nil {
				require.ErrorIs(t, err, row.want)
				require.Empty(t, result.Secret)
			} else {
				require.NoError(t, err)
				require.NotEmpty(t, result.Secret)
			}
			if row.bound || row.bindingErr != nil {
				require.Zero(t, defaultReads, "existing ownership must not repeat signup policy reads")
			} else {
				require.Equal(t, 1, defaultReads)
			}
			if row.bound {
				require.NotNil(t, probe.completion)
				require.Nil(t, probe.completion.NewUser)
				require.Nil(t, probe.completion.Artifacts)
			} else {
				require.Nil(t, probe.completion)
			}
		})
	}
}

// TestCentralRegistrationPreservesDefaultsOutage completes a new-account callback
// with missing or unverified email and distinguishes those refusals from a failed
// policy read. Each failure must preserve its recovery category before local
// account or session persistence, without becoming a continuity-proof error.
func TestCentralRegistrationPreservesDefaultsOutage(t *testing.T) {
	unverified := false
	for _, row := range []struct {
		name     string // isolated signup policy outcome
		err      error  // repository read failure result
		force    bool   // successful read requires verified email
		email    string // signed central email claim
		verified *bool  // signed central verification claim
		want     error  // expected stable callback category
	}{
		{name: "read failure", err: errors.New("fixture settings outage"), want: ErrCentralUnavailable},
		{name: "verified email missing", force: true, want: ErrEmailVerifyRequired},
		{name: "central email unverified", force: true, email: "new@example.test", verified: &unverified, want: ErrEmailVerifyRequired},
	} {
		t.Run(row.name, func(t *testing.T) {
			flow, probe, state, browser, _ := centralLoginFixture(t, CentralIntentRegister)
			probe.claims.Email, probe.claims.EmailVerified = row.email, row.verified
			flow.Auth = &AuthService{AuthDependencies: &AuthDependencies{Settings: &centralRegistrationSettings{}}}
			flow.SignupDefaults = func(context.Context) (*AuthSourceDefaultSettings, error) {
				return &AuthSourceDefaultSettings{ForceEmailOnThirdPartySignup: row.force}, row.err
			}
			result, err := flow.Finish(t.Context(), state, browser, "single-use-provider-code")
			require.ErrorIs(t, err, row.want)
			require.NotErrorIs(t, err, ErrCentralProofRequired)
			require.True(t, probe.checkedBinding)
			require.Nil(t, probe.completion)
			require.Empty(t, result.Secret)
		})
	}
}

// centralLoginFixture prepares independent provider observations and a consumed
// browser intent for the production completion method. Its transparent cipher
// is a test boundary and makes no assertion about encrypted storage.
func centralLoginFixture(t *testing.T, intent string) (*CentralFlow, *centralLoginProbe, string, string, time.Time) {
	t.Helper()
	policy, session, status, now := centralFixture()
	state, browser := strings.Repeat("a", 64), strings.Repeat("b", 64)
	issuer := "https://identity.example.test/realms/test"
	transactionIntent := CentralLoginIntent{Intent: intent, StateDigest: CentralSecretDigest(state), BrowserDigest: CentralSecretDigest(browser), Issuer: issuer, ClientID: "gettok-test", AuthorityIncarnation: policy.AuthorityIncarnation, Nonce: "test-nonce", Verifier: "test-verifier"}
	encoded, err := json.Marshal(transactionIntent)
	require.NoError(t, err)
	authenticatedAt := session.Admission.AuthenticatedAt
	probe := &centralLoginProbe{
		transaction: CentralLoginTransaction{StateDigest: transactionIntent.StateDigest, BrowserDigest: transactionIntent.BrowserDigest, Ciphertext: string(encoded), CreatedAt: now, ExpiresAt: now.Add(CentralAdmissionBudget)},
		claims:      OIDCVerifiedClaims{Issuer: issuer, Subject: "verified-subject", AuthenticatedAt: &authenticatedAt, ExpiresAt: now.Add(10 * time.Minute)},
		resolution:  CentralResolution{Status: status, Admission: session.Admission},
	}
	flow := &CentralFlow{Options: CentralLoginOptions{Policy: policy, OIDC: OIDCOAuthOptions{IssuerURL: issuer, ClientID: transactionIntent.ClientID}}, Store: probe, Provider: probe, Authority: probe, Cipher: probe, Now: func() time.Time { return now }}
	return flow, probe, state, browser, now
}

// Encrypt exposes the initiated intent without claiming a cryptographic storage check.
func (p *centralLoginProbe) Encrypt(value string) (string, error) { return value, nil }

// SaveLogin captures an initiated transaction without modeling durable database persistence.
func (p *centralLoginProbe) SaveLogin(_ context.Context, transaction CentralLoginTransaction) error {
	p.saved = &transaction
	return nil
}

// ConsumeLogin supplies the prepared transaction without modeling database consumption.
func (p *centralLoginProbe) ConsumeLogin(context.Context, string, string, time.Time) (CentralLoginTransaction, error) {
	return p.transaction, nil
}

// Decrypt exposes the prebuilt intent without claiming a cryptographic storage check.
func (p *centralLoginProbe) Decrypt(value string) (string, error) { return value, nil }

// ExchangeCode supplies disposable credentials to the callback's provider boundary.
func (p *centralLoginProbe) ExchangeCode(context.Context, OIDCOAuthOptions, string, string, string) (*OIDCTokenResponse, error) {
	return &OIDCTokenResponse{AccessToken: "test-access", IDToken: "test-id", TokenType: "Bearer"}, nil
}

// ValidateIDToken supplies the fixture's independently chosen signed identity observations.
func (p *centralLoginProbe) ValidateIDToken(context.Context, OIDCOAuthOptions, string, string) (*OIDCVerifiedClaims, error) {
	return &p.claims, nil
}

// FetchUserInfo supplies the matching subject without any verified email claim.
func (p *centralLoginProbe) FetchUserInfo(context.Context, OIDCOAuthOptions, *OIDCTokenResponse) (*OIDCUserInfoClaims, error) {
	return &OIDCUserInfoClaims{Subject: p.claims.Subject}, nil
}

// ResolveSelf returns the independently supplied account and original admission observations.
func (p *centralLoginProbe) ResolveSelf(context.Context, string, string) (CentralResolution, error) {
	return p.resolution, nil
}

// RecordAccountStatus accepts the callback observation without modeling durable publication.
func (p *centralLoginProbe) RecordAccountStatus(context.Context, CentralStatusEvidence) error {
	return nil
}

// HasBinding records the preflight and rejects arguments that differ from the
// verified fixture identity. Its configured result models only an observation;
// the independent commit outcome remains authoritative.
func (p *centralLoginProbe) HasBinding(_ context.Context, account CentralAccountReference, issuer, subject string) (bool, error) {
	p.checkedBinding = true
	if account != p.resolution.Status.Account || issuer != p.claims.Issuer || subject != p.claims.Subject {
		return false, ErrCentralConflict
	}
	return p.bound, p.bindingErr
}

// CompleteLogin captures the issued evidence before returning its configured
// final result. Successful fixtures retain the input session and never report a
// newly created user, so optional signup effects remain outside these tests.
func (p *centralLoginProbe) CompleteLogin(_ context.Context, input CentralLoginCompletion) (CentralLoginCommit, error) {
	p.completion = &input
	return CentralLoginCommit{Session: input.Session}, p.commitErr
}

// IsRegistrationEnabled permits account creation to reach the invitation requirement.
func (*centralRegistrationSettings) IsRegistrationEnabled(context.Context) bool { return true }

// IsInvitationCodeEnabled requires an unused invitation for each unbound identity.
func (*centralRegistrationSettings) IsInvitationCodeEnabled(context.Context) bool { return true }

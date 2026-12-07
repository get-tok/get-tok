package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
)

// native_client.go authorizes the fixed Desktop application and retains owned
// recipient operations across interrupted requests. Browser authentication stays
// with the existing identity owner. A browser decision binds the exact client,
// resource, installation, callback and S256 challenge before a single-use code
// can become scoped application credentials. Account changes and revoked grants
// never transfer existing inference keys to a different payer.
//
// Recipient creation saves a random credential before calling the native key
// owner. Retrying the same operation recovers that credential instead of issuing
// another live key. Database admission rejects pending and revoked bindings, so
// a process failure between native creation and binding publication cannot make
// an orphan spendable. An externally supplied authority epoch fences restored
// database snapshots without creating another identity registry.

const (
	// Native client constants limit this private protocol to its reviewed Desktop
	// consumer and distinguish managed keys during uncached gateway admission.
	NativeClientID        = "agent-teams-desktop"
	NativeKeyPrefix       = "sk-gtkn-"
	NativeContractVersion = 1
)

var (
	// Native protocol errors distinguish invalid authority from recoverable owner
	// conflicts; their stable codes cross both language and process boundaries.
	ErrNativeInvalid         = apperror.BadRequest("NATIVE_INVALID_REQUEST", "Invalid native application request")
	ErrNativeUnauthorized    = apperror.Unauthorized("NATIVE_AUTHORIZATION_REQUIRED", "Connect this application again")
	ErrNativeConflict        = apperror.Conflict("NATIVE_OWNERSHIP_CONFLICT", "The application operation conflicts with retained state")
	ErrNativeUsageIncomplete = apperror.ServiceUnavailable("NATIVE_USAGE_INCOMPLETE", "Usage is still being finalized")
	ErrNativeStale           = apperror.Conflict("NATIVE_STALE_REVISION", "The application binding changed; refresh its state")
	nativeOpaqueID           = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	nativeVerifier           = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
)

// native_client.go authorizes the fixed Desktop application and retains owned
// recipient operations across interrupted requests. Browser authentication stays
// with the existing identity owner. A browser decision binds the exact client,
// resource, installation, callback and S256 challenge before a single-use code
// can become scoped application credentials. Account changes and revoked grants
// never transfer existing inference keys to a different payer.
//
// Recipient creation saves a random credential before calling the native key
// owner. Retrying the same operation recovers that credential instead of issuing
// another live key. Database admission rejects pending and revoked bindings, so
// a process failure between native creation and binding publication cannot make
// an orphan spendable. An externally supplied authority epoch fences restored
// database snapshots without creating another identity registry.

const (
	// Native client constants limit this private protocol to its reviewed Desktop
	// consumer and distinguish managed keys during uncached gateway admission.
	NativeClientID        = "agent-teams-desktop"
	NativeKeyPrefix       = "sk-gtkn-"
	NativeContractVersion = 1
)

var (
	// Native protocol errors distinguish invalid authority from recoverable owner
	// conflicts; their stable codes cross both language and process boundaries.
	ErrNativeInvalid         = apperror.BadRequest("NATIVE_INVALID_REQUEST", "Invalid native application request")
	ErrNativeUnauthorized    = apperror.Unauthorized("NATIVE_AUTHORIZATION_REQUIRED", "Connect this application again")
	ErrNativeConflict        = apperror.Conflict("NATIVE_OWNERSHIP_CONFLICT", "The application operation conflicts with retained state")
	ErrNativeUsageIncomplete = apperror.ServiceUnavailable("NATIVE_USAGE_INCOMPLETE", "Usage is still being finalized")
	ErrNativeStale           = apperror.Conflict("NATIVE_STALE_REVISION", "The application binding changed; refresh its state")
	nativeOpaqueID           = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
)

	// This refusal precedes a new recipient claim, never retained-claim recovery.
	ErrNativeRecipientUnavailable = apperror.BadRequest("NATIVE_RECIPIENT_UNAVAILABLE_BEFORE_ALLOCATION", "The selected model is unavailable")
)

// NativeConnection describes authority without exposing credentials or browser
// sessions. Revision fences replacement operations within one application grant.
type NativeConnection struct {
	ContractVersion int      `json:"contractVersion"` // supported private contract version
	AccountID       string   `json:"accountId"`       // decimal local account identifier
	GrantID         string   `json:"grantId"`         // opaque application grant identifier
	InstallationID  string   `json:"installationId"`  // opaque local installation identifier
	Revision        int64    `json:"revision"`        // committed grant change revision
	Capabilities    []string `json:"capabilities"`    // fixed approved application capabilities
	// SecurityVersion captures existing account credential continuity. HTTP views
	// omit it because only native request-time authorization interprets this fact.
	SecurityVersion int64 `json:"-"`
	// CentralSessionID retains the exact approved central proof without exposing a browser credential.
	CentralSessionID string `json:"-"`
}

// NativeAuthorizeRequest binds one browser attempt to its original native
// callback, requested installation and proof-key challenge.
type NativeAuthorizeRequest struct {
	ClientID       string `json:"clientId"`       // fixed public application identifier
	Resource       string `json:"resource"`       // canonical configured service origin
	InstallationID string `json:"installationId"` // opaque local installation identifier
	State          string `json:"state"`          // native callback correlation value
	CodeChallenge  string `json:"codeChallenge"`  // base64url S256 verifier digest
	RedirectURI    string `json:"redirectUri"`    // exact loopback callback address
}

// NativeAuthorization retains browser ownership and bounded approval state.
type NativeAuthorization struct {
	NativeAuthorizeRequest           // immutable native attempt parameters
	ID                     string    `json:"attemptId"` // opaque browser request identifier
	ExpiresAt              time.Time `json:"expiresAt"` // exclusive approval request deadline
	BrowserUserID          int64     `json:"-"`         // authenticated browser account identifier
	BrowserSessionID       string    `json:"-"`         // original browser session binding
}

// NativeTokenRequest submits exactly one code exchange or refresh rotation.
type NativeTokenRequest struct {
	GrantType    string `json:"grantType"`              // authorization_code or refresh_token
	ClientID     string `json:"clientId"`               // fixed public application identifier
	Resource     string `json:"resource"`               // exact configured service origin
	Code         string `json:"code,omitempty"`         // one-use browser authorization code
	CodeVerifier string `json:"codeVerifier,omitempty"` // original PKCE verifier material
	RedirectURI  string `json:"redirectUri,omitempty"`  // original loopback callback address
	RefreshToken string `json:"refreshToken,omitempty"` // rotating application refresh credential
}

// NativeTokenPair exposes credentials only to the native main-process exchange.
type NativeTokenPair struct {
	ContractVersion int              `json:"contractVersion"` // supported private contract version
	AccessToken     string           `json:"accessToken"`     // short-lived application bearer credential
	RefreshToken    string           `json:"refreshToken"`    // single-use application refresh credential
	ExpiresAt       time.Time        `json:"expiresAt"`       // exclusive access credential deadline
	Connection      NativeConnection `json:"connection"`      // sanitized approved account authority
}

// NativeRecipientRequest fixes one recipient's permitted launch selection.
type NativeRecipientRequest struct {
	OperationID      string `json:"operationId"`      // durable local mutation identity
	ExpectedRevision int64  `json:"expectedRevision"` // previous binding revision or zero
	SubscriptionID   string `json:"subscriptionId"`   // decimal selected subscription identifier
	GroupID          string `json:"groupId"`          // decimal permitted routing group
	ModelID          string `json:"modelId"`          // exact permitted model identifier
	RuntimeID        string `json:"runtimeId"`        // actual supported execution runtime
}

// NativeRecipient retains a pending or committed credential under one grant.
type NativeRecipient struct {
	BindingID      string `json:"bindingId"`      // opaque Desktop recipient reference
	KeyID          string `json:"keyId"`          // decimal native credential identifier
	Revision       int64  `json:"revision"`       // committed binding change revision
	Credential     string `json:"credential"`     // secret restricted to main custody
	Endpoint       string `json:"endpoint"`       // authoritative inference gateway base
	SubscriptionID string `json:"subscriptionId"` // selected native grant identifier
	GroupID        string `json:"groupId"`        // selected permitted routing group
	ModelID        string `json:"modelId"`        // selected permitted model identifier
	RuntimeID      string `json:"runtimeId"`      // actual execution runtime identifier
	GrantID        string `json:"-"`              // owning application grant identifier
	UserID         int64  `json:"-"`              // owning native account identifier
	State          string `json:"-"`              // pending, active, revoking or revoked
	OperationID    string `json:"-"`              // retained mutation replay identity
	PayloadHash    string `json:"-"`              // immutable original mutation digest
}

// NativeAllowanceWindow carries one named constraint without summing overlapping
// paid-period, daily and weekly usage into a fictitious balance.
type NativeAllowanceWindow struct {
	Kind      string    `json:"kind"`      // paid_period, daily or weekly
	Unit      string    `json:"unit"`      // authoritative native billing unit
	StartsAt  time.Time `json:"startsAt"`  // inclusive quota window boundary
	EndsAt    time.Time `json:"endsAt"`    // exclusive quota window boundary
	Limit     *string   `json:"limit"`     // finite decimal allowance or null
	Used      *string   `json:"used"`      // observed decimal usage or null
	Remaining *string   `json:"remaining"` // finite decimal remainder or null
	Unlimited bool      `json:"unlimited"` // explicit absence of finite limit
}

// NativeSubscriptionView identifies the selected native paid period and plan.
type NativeSubscriptionView struct {
	ID            string    `json:"id"`            // decimal issued subscription identifier
	PlanID        string    `json:"planId"`        // decimal source plan identifier
	PlanName      string    `json:"planName"`      // immutable purchased display name
	Status        string    `json:"status"`        // native effective subscription status
	StartsAt      time.Time `json:"startsAt"`      // inclusive paid period boundary
	EndsAt        time.Time `json:"endsAt"`        // exclusive paid period boundary
	RenewalStatus string    `json:"renewalStatus"` // observed renewal state or unknown
	// CancellationEffectiveAt comes from the selected cycle's original purchase.
	// A missing observation remains null and never borrows the paid period end.
	CancellationEffectiveAt *time.Time `json:"cancellationEffectiveAt"`
}

// NativeSubscriptionStatus reports funding independently from application login.
type NativeSubscriptionStatus struct {
	ContractVersion int                     `json:"contractVersion"` // supported private contract version
	ObservedAt      time.Time               `json:"observedAt"`      // authoritative observation timestamp
	AccountID       string                  `json:"accountId"`       // decimal authorized account identifier
	GrantID         string                  `json:"grantId"`         // owning application grant identifier
	FundingMode     string                  `json:"fundingMode"`     // subscription-only selected funding source
	Available       bool                    `json:"available"`       // current authoritative admission availability
	Reason          *string                 `json:"reason"`          // unavailable reason or null
	Subscription    *NativeSubscriptionView `json:"subscription"`    // selected native grant or null
	Windows         []NativeAllowanceWindow `json:"windows"`         // overlapping named quota constraints
	Freshness       string                  `json:"freshness"`       // current or explicitly partial observation
}

// NativeModel describes a qualified runtime, protocol and funding combination.
type NativeModel struct {
	ID             string  `json:"id"`             // exact requestable model identifier
	DisplayName    string  `json:"displayName"`    // operator configured model name
	GroupID        string  `json:"groupId"`        // permitted native routing group
	SubscriptionID string  `json:"subscriptionId"` // selected eligible subscription identifier
	RuntimeID      string  `json:"runtimeId"`      // actual qualified execution runtime
	Protocol       string  `json:"protocol"`       // qualified inference wire protocol
	Endpoint       string  `json:"endpoint"`       // canonical inference gateway base
	Available      bool    `json:"available"`      // qualified and presently selectable combination
	Reason         *string `json:"reason"`         // unavailable explanation or null
}

// NativeModelCatalog carries the configured combinations for this approved account.
type NativeModelCatalog struct {
	ContractVersion int           `json:"contractVersion"` // supported private contract version
	ObservedAt      time.Time     `json:"observedAt"`      // server catalog observation timestamp
	Models          []NativeModel `json:"models"`          // permitted qualified runtime combinations
}

// NativeClientRepository owns atomic authority transitions and durable binding
// claims. Every credential and grant lookup enforces the supplied restore epoch.
type NativeClientRepository interface {
	// Begin persists a bounded attempt before its URL is returned.
	Begin(context.Context, NativeAuthorization) error
	// Review binds the first authenticated browser and rejects foreign session reuse.
	Review(context.Context, string, int64, string) (*NativeAuthorization, error)
	// Approve consumes one browser decision and retains its exact code binding.
	Approve(context.Context, string, int64, string, int64, string, string, string) (*NativeAuthorization, error)
	// Exchange consumes matching proof once and durably stores the replacement credentials.
	Exchange(context.Context, NativeTokenRequest, string, string, string, time.Time) (*NativeConnection, error)
	// Authenticate resolves current authority using an uncached bearer credential lookup.
	Authenticate(context.Context, string) (*NativeConnection, error)
	// AuthenticateRevocation accepts retained credentials only to confirm their own revocation.
	AuthenticateRevocation(context.Context, string) (*NativeConnection, error)
	// PrepareRecipient durably claims one secret and request before native key creation.
	PrepareRecipient(context.Context, NativeConnection, string, NativeRecipientRequest, string, string) (*NativeRecipient, error)
	// CompleteRecipient publishes a native credential only while its grant remains active.
	CompleteRecipient(context.Context, NativeConnection, *NativeRecipient, string) error
	// Recipient reads an owned binding including retired history for usage recovery.
	Recipient(context.Context, NativeConnection, string, string) (*NativeRecipient, error)
	// Revoke marks authority unusable and retains pending native credential cleanup.
	Revoke(context.Context, NativeConnection, string, int64) error
	// PendingRevocations returns bounded durable cleanup work without reviving spend authority.
	PendingRevocations(context.Context, int) ([]NativeRecipient, error)
	// CompleteRevocation records confirmed native retirement while retaining source identity.
	CompleteRevocation(context.Context, NativeRecipient) error
	// RevocationPending checks remaining cleanup for only the requested authority.
	RevocationPending(context.Context, NativeConnection, string) (bool, error)
	// Prune removes temporary proofs without deleting retained authority history.
	Prune(context.Context) error
}

// NativeRecipientKeys delegates credential validation and creation to its existing
// native owner, keeping application authority separate from inference permission.
type NativeRecipientKeys interface {
	// Ensure creates or recovers the exact pending credential under its native owner.
	Ensure(context.Context, NativeRecipient) (string, error)
	// Revoke retires the exact owned credential, including an interrupted creation.
	Revoke(context.Context, NativeRecipient) error
}

// NativeClientResources supplies authoritative product reads for approved accounts.
type NativeClientResources interface {
	// Status reads the selected funding state without requiring spendable inference credentials.
	Status(context.Context, NativeConnection) (*NativeSubscriptionStatus, error)
	// Models returns configured qualified combinations intersected with current native account permission.
	Models(context.Context, NativeConnection) (*NativeModelCatalog, error)
	// Usage reads retained owned-key history, including sources whose inference authority is revoked.
	Usage(context.Context, NativeConnection, NativeRecipient, string, string) (any, error)
}

// NativeAccountReader loads current account continuity for each authority use.
type NativeAccountReader interface {
	// GetByID reads current account security state without trusting previous token claims.
	GetByID(context.Context, int64) (*User, error)
}

// NativeCentralSessionAuthority preserves existing configured Identity assurance.
// The retained digest selects server-owned evidence and is never supplied by
// native request JSON. Implementations must recheck original proof and current
// account status rather than turn a prior approval into indefinite continuity.
type NativeCentralSessionAuthority interface {
	// CheckNativeSession reevaluates the exact human proof for the requested operation.
	CheckNativeSession(context.Context, int64, string, CentralAccessClass) error
}

// NativeClientService coordinates the fixed application profile and owner ports.
type NativeClientService struct {
	store     NativeClientRepository        // durable native authority transitions
	users     NativeAccountReader           // current native account authority
	keys      NativeRecipientKeys           // existing credential domain owner
	resources NativeClientResources         // native funding and usage owner
	origin    string                        // canonical configured GetTok origin
	central   NativeCentralSessionAuthority // existing central human-proof owner
}

// NewNativeClientService validates the configured service origin before serving
// native requests. HTTPS is required except for an explicit loopback development
// deployment; callers own storage and resource adapter lifetimes.
func NewNativeClientService(origin string, store NativeClientRepository, users NativeAccountReader, keys NativeRecipientKeys, resources NativeClientResources, central NativeCentralSessionAuthority) (*NativeClientService, error) {
	u, err := url.Parse(origin)
	validOrigin := err == nil && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == "" && u.Host != "" &&
		(u.Scheme == "https" || (u.Scheme == "http" && u.Hostname() == "127.0.0.1"))
	if !validOrigin || store == nil || users == nil || keys == nil || resources == nil {
		return nil, ErrNativeInvalid
	}
	return &NativeClientService{store: store, users: users, keys: keys, resources: resources, origin: origin, central: central}, nil
}

// Begin validates the native callback and persists one bounded browser attempt.
// Random request identifiers carry no authority until an authenticated browser
// approves the same request and its PKCE verifier is successfully exchanged.
func (s *NativeClientService) Begin(ctx context.Context, request NativeAuthorizeRequest) (*NativeAuthorization, string, error) {
	callback, err := url.Parse(request.RedirectURI)
	challenge, decodeErr := base64.RawURLEncoding.DecodeString(request.CodeChallenge)
	if err != nil || decodeErr != nil || len(challenge) != sha256.Size || base64.RawURLEncoding.EncodeToString(challenge) != request.CodeChallenge || request.ClientID != NativeClientID || request.Resource != s.origin || !nativeOpaqueID.MatchString(request.InstallationID) || !nativeOpaqueID.MatchString(request.State) || callback.Scheme != "http" || callback.Hostname() != "127.0.0.1" || callback.Port() == "" || callback.Path != "/gettok/callback" || callback.User != nil || callback.RawQuery != "" || callback.Fragment != "" {
		return nil, "", ErrNativeInvalid
	}
	port, err := strconv.Atoi(callback.Port())
	if err != nil || port < 1024 || port > 65535 {
		return nil, "", ErrNativeInvalid
	}
	attempt := NativeAuthorization{NativeAuthorizeRequest: request, ID: NativeRandomCredential(""), ExpiresAt: time.Now().UTC().Add(5 * time.Minute)}
	if err := s.store.Begin(ctx, attempt); err != nil {
		return nil, "", err
	}
	return &attempt, s.origin + "/native/authorize?request=" + url.QueryEscape(attempt.ID), nil
}

// Review binds the browser ticket after existing human authentication succeeds.
// Browser account and session must remain the same when the user submits the
// decision; this service never accepts either identity from request JSON.
func (s *NativeClientService) Review(ctx context.Context, attemptID string, userID int64, sessionID string) (*NativeAuthorization, error) {
	if !nativeOpaqueID.MatchString(attemptID) || userID <= 0 || sessionID == "" {
		return nil, ErrNativeInvalid
	}
	return s.store.Review(ctx, attemptID, userID, sessionID)
}

// Approve consumes a browser decision and returns only a one-use code through
// the recorded callback. Denial retains a consumed attempt without creating
// usable application authority; current account continuity is checked before
// approval and again during token and resource requests.
func (s *NativeClientService) Approve(ctx context.Context, attemptID string, userID int64, sessionID string, allow bool) (string, error) {
	user, err := s.currentUser(ctx, userID)
	if err != nil {
		return "", err
	}
	centralSession := ""
	if user.CentralManaged {
		if s.central == nil {
			return "", ErrCentralProofRequired
		}
		if err := s.central.CheckNativeSession(ctx, userID, sessionID, CentralAccessSensitive); err != nil {
			return "", err
		}
		centralSession = sessionID
	}
	code := ""
	if allow {
		code = NativeRandomCredential("")
	}
	attempt, err := s.store.Approve(ctx, attemptID, userID, sessionID, ResolvedTokenVersion(user), NativeDigest(code), code, centralSession)
	if err != nil {
		return "", err
	}
	callback, err := url.Parse(attempt.RedirectURI)
	if err != nil {
		return "", ErrNativeInvalid
	}
	query := callback.Query()
	query.Set("state", attempt.State)
	query.Set("iss", s.origin)
	if allow {
		query.Set("code", code)
	} else {
		query.Set("error", "access_denied")
	}
	callback.RawQuery = query.Encode()
	return callback.String(), nil
}

// Token rotates credentials only after the repository commits its one-use
// transition. A lost refresh response requires a fresh browser approval; the
// consumed refresh credential never becomes reusable to hide that uncertainty.
func (s *NativeClientService) Token(ctx context.Context, request NativeTokenRequest) (*NativeTokenPair, error) {
	if request.ClientID != NativeClientID || request.Resource != s.origin {
		return nil, ErrNativeInvalid
	}
	proof := ""
	switch request.GrantType {
	case "authorization_code":
		if !nativeOpaqueID.MatchString(request.Code) || !nativeVerifier.MatchString(request.CodeVerifier) || request.RefreshToken != "" {
			return nil, ErrNativeInvalid
		}
		digest := sha256.Sum256([]byte(request.CodeVerifier))
		proof = base64.RawURLEncoding.EncodeToString(digest[:])
	case "refresh_token":
		if !nativeOpaqueID.MatchString(request.RefreshToken) || request.Code != "" || request.CodeVerifier != "" || request.RedirectURI != "" {
			return nil, ErrNativeInvalid
		}
	default:
		return nil, ErrNativeInvalid
	}
	access, refresh := NativeRandomCredential(""), NativeRandomCredential("")
	expires := time.Now().UTC().Add(15 * time.Minute)
	connection, err := s.store.Exchange(ctx, request, proof, NativeDigest(access), NativeDigest(refresh), expires)
	if err != nil {
		return nil, err
	}
	if err := s.checkAccount(ctx, *connection); err != nil {
		return nil, err
	}
	return &NativeTokenPair{ContractVersion: NativeContractVersion, AccessToken: access, RefreshToken: refresh, ExpiresAt: expires, Connection: *connection}, nil
}

// Authenticate reads current application authority and native account continuity.
// Failed account reads deny the request; an unavailable identity owner cannot
// be interpreted as permission to use a previously observed account.
func (s *NativeClientService) Authenticate(ctx context.Context, token string) (*NativeConnection, error) {
	if !nativeOpaqueID.MatchString(token) {
		return nil, ErrNativeUnauthorized
	}
	connection, err := s.store.Authenticate(ctx, NativeDigest(token))
	if err != nil {
		return nil, err
	}
	if err := s.checkAccount(ctx, *connection); err != nil {
		return nil, err
	}
	return connection, nil
}

// AuthenticateForRevocation accepts retained authority only for withdrawing that
// same grant. A lost revocation response can therefore be reconciled without
// making the token usable for status reads, key creation or inference again.
func (s *NativeClientService) AuthenticateForRevocation(ctx context.Context, token string) (*NativeConnection, error) {
	if !nativeOpaqueID.MatchString(token) {
		return nil, ErrNativeUnauthorized
	}
	return s.store.AuthenticateRevocation(ctx, NativeDigest(token))
}

// EnsureRecipient claims one immutable operation before delegating native key
// creation. Lost responses and concurrent identical requests reuse the same
// secret, while a changed payload or revision rejects before additional spend
// authority is issued. Publication checks the grant again after key creation,
// and gateway admission rejects any still-pending binding during that gap.
func (s *NativeClientService) EnsureRecipient(ctx context.Context, connection NativeConnection, bindingID string, request NativeRecipientRequest) (*NativeRecipient, error) {
	if !nativeOpaqueID.MatchString(bindingID) || !nativeOpaqueID.MatchString(request.OperationID) || request.ExpectedRevision < 0 {
		return nil, ErrNativeInvalid
	}
	if err := s.checkAccountAccess(ctx, connection, CentralAccessSensitive); err != nil {
		return nil, err
	}

	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	digest := NativeDigest(string(payload))
	retained, lookupErr := s.store.Recipient(ctx, connection, bindingID, "")
	if lookupErr == nil {
		if retained.OperationID != request.OperationID || retained.PayloadHash != digest {
			return nil, ErrNativeConflict
		}
		if request.ExpectedRevision != 0 && request.ExpectedRevision != retained.Revision {
			return nil, ErrNativeStale
		}
		if retained.State != "pending" && retained.State != "active" {
			return nil, ErrNativeConflict
		}
		// Recovery preserves an already owned credential even after its old period
		// expires. The key owner refuses to recreate a known deleted key; admission
		// independently requires current paid funding before this credential can spend.
		return s.completeNativeRecipient(ctx, connection, retained)
	}
	if !errors.Is(lookupErr, ErrNativeUnauthorized) {
		return nil, lookupErr
	}
	catalog, err := s.resources.Models(ctx, connection)
	if err != nil {
		return nil, err
	}
	allowed := false
	for _, model := range catalog.Models {
		if model.Available && model.ID == request.ModelID && model.GroupID == request.GroupID && model.SubscriptionID == request.SubscriptionID && model.RuntimeID == request.RuntimeID {
			allowed = true
		}
	}
	if !allowed {
		return nil, ErrNativeRecipientUnavailable
	}
	recipient, err := s.store.PrepareRecipient(ctx, connection, bindingID, request, digest, NativeRandomCredential(NativeKeyPrefix))
	if err != nil {
		return nil, err
	}
	return s.completeNativeRecipient(ctx, connection, recipient)
}

// completeNativeRecipient publishes an exact original secret after native owner
// recovery. Grant revision and denial are checked again after key persistence,
// so a concurrent withdrawal cannot publish newly spendable authority.
func (s *NativeClientService) completeNativeRecipient(ctx context.Context, connection NativeConnection, recipient *NativeRecipient) (*NativeRecipient, error) {
	keyID, err := s.keys.Ensure(ctx, *recipient)
	if err != nil {
		return nil, err
	}
	if err := s.store.CompleteRecipient(ctx, connection, recipient, keyID); err != nil {
		return nil, err
	}
	recipient.KeyID = keyID
	recipient.State = "active"
	return recipient, nil
}

// Status delegates an authorized account read without testing inference access.
func (s *NativeClientService) Status(ctx context.Context, connection NativeConnection) (*NativeSubscriptionStatus, error) {
	return s.resources.Status(ctx, connection)
}

// Models returns only the product owner's qualified runtime and model selections.
func (s *NativeClientService) Models(ctx context.Context, connection NativeConnection) (*NativeModelCatalog, error) {
	return s.resources.Models(ctx, connection)
}

// Usage preserves an owned source's historical identity after credential retirement.
// Date interpretation belongs to the native usage adapter and must be explicit
// UTC; missing analytics return an error rather than an invented empty result.
func (s *NativeClientService) Usage(ctx context.Context, connection NativeConnection, bindingID, keyID, start, end string) (any, error) {
	if !nativeOpaqueID.MatchString(bindingID) {
		return nil, ErrNativeInvalid
	}
	if keyID != "" {
		if _, err := NativeDecimalID(keyID); err != nil {
			return nil, err
		}
	}
	recipient, err := s.store.Recipient(ctx, connection, bindingID, keyID)
	if err != nil {
		return nil, err
	}
	return s.resources.Usage(ctx, connection, *recipient, start, end)
}

// Revoke commits denial before attempting native key cleanup. The returned
// pending flag describes retained cleanup work; all affected grant and binding
// admission is already denied even when a native deletion cannot yet finish.
func (s *NativeClientService) Revoke(ctx context.Context, connection NativeConnection, bindingID string, revision int64) (bool, error) {
	if bindingID != "" && !nativeOpaqueID.MatchString(bindingID) {
		return false, ErrNativeInvalid
	}
	if err := s.store.Revoke(ctx, connection, bindingID, revision); err != nil {
		return false, err
	}
	_ = s.RecoverRevocations(ctx)
	pending, err := s.store.RevocationPending(ctx, connection, bindingID)
	if err != nil {
		return true, nil
	}
	return pending, nil
}

// RecoverRevocations resumes durable cleanup through the existing lifecycle's
// bounded tick. Failed deletions remain pending while independent bindings
// continue cleanup; later passes retry exact secrets without replacement keys.
func (s *NativeClientService) RecoverRevocations(ctx context.Context) error {
	if err := s.store.Prune(ctx); err != nil {
		return err
	}
	items, err := s.store.PendingRevocations(ctx, 100)
	if err != nil {
		return err
	}
	var firstErr error
	for _, item := range items {
		if err := s.keys.Revoke(ctx, item); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := s.store.CompleteRevocation(ctx, item); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
	}
	return firstErr
}

// currentUser loads the unchanged active local account for either login owner.
// Central users retain their existing identity owner; operation-specific proof
// is checked separately against the exact browser session bound to the grant.
func (s *NativeClientService) currentUser(ctx context.Context, userID int64) (*User, error) {
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" {
		return nil, ErrNativeUnauthorized
	}
	return user, nil
}

// checkAccount compares retained authority with current native security facts.
func (s *NativeClientService) checkAccount(ctx context.Context, connection NativeConnection) error {
	return s.checkAccountAccess(ctx, connection, CentralAccessOrdinary)
}

// checkAccountAccess preserves local credential continuity and central assurance.
// Replaying a recipient operation requires the same sensitive policy as its
// original creation. A legacy grant cannot acquire central authority merely
// because its local owner later becomes central managed; fresh browser approval
// must bind the precise qualified central session first. Conversely, removing
// an account's central flag cannot turn an existing central grant into legacy
// authority, so both directions fail until a deliberate new approval occurs.
func (s *NativeClientService) checkAccountAccess(ctx context.Context, connection NativeConnection, access CentralAccessClass) error {
	id, err := strconv.ParseInt(connection.AccountID, 10, 64)
	if err != nil || id <= 0 {
		return ErrNativeUnauthorized
	}
	user, err := s.currentUser(ctx, id)
	if err != nil {
		return err
	}
	if !user.CentralManaged && ResolvedTokenVersion(user) != connection.SecurityVersion {
		return ErrNativeUnauthorized
	}
	if user.CentralManaged {
		if s.central == nil || connection.CentralSessionID == "" {
			return ErrCentralProofRequired
		}
		return s.central.CheckNativeSession(ctx, id, connection.CentralSessionID, access)
	}
	if connection.CentralSessionID != "" {
		return ErrNativeUnauthorized
	}
	return nil
}

// NativeRandomCredential produces canonical random material for private protocol
// identities. The optional prefix identifies managed inference credentials only;
// it conveys no account, subscription or installation information.
func NativeRandomCredential(prefix string) string {
	value := make([]byte, 32)
	_, _ = rand.Read(value)
	return prefix + base64.RawURLEncoding.EncodeToString(value)
}

// NativeDigest hashes opaque credential material before durable authority storage.
func NativeDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

// NativeCapabilities returns independent fixed capability slices for public views.
func NativeCapabilities() []string {
	return []string{"subscription:read", "models:read", "usage:read", "recipients:manage"}
}

// NativeDecimalID validates lossless positive native identifiers at the boundary.
func NativeDecimalID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != value {
		return 0, fmt.Errorf("%w: identifier", ErrNativeInvalid)
	}
	return id, nil
}

// NativeBearer extracts only a single correctly prefixed application bearer value.
func NativeBearer(header string) string {
	if !strings.HasPrefix(header, "Bearer ") || strings.Contains(strings.TrimPrefix(header, "Bearer "), " ") {
		return ""
	}
	return strings.TrimPrefix(header, "Bearer ")
}

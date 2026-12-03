//go:build integration && native_identity

package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	dbent "github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/identity/authconfig"
	identityhttp "github.com/TokenFlux/TokenRouter/internal/identity/httpapi"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	"github.com/TokenFlux/TokenRouter/internal/identity/provider"
	cryptoinfra "github.com/TokenFlux/TokenRouter/internal/infra/crypto"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	"github.com/TokenFlux/TokenRouter/internal/server/httpconfig"
	"github.com/TokenFlux/TokenRouter/internal/server/middleware"
	"github.com/TokenFlux/TokenRouter/internal/settings"
	settingspostgres "github.com/TokenFlux/TokenRouter/internal/settings/postgres"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
	"github.com/TokenFlux/TokenRouter/internal/web"
)

// identity_central_integration_test.go joins the production GetTok BFF
// with a real Identity HTTP server, Keycloak authorization-code flow and migrated
// PostgreSQL storage. The explicitly selected native_identity tag requires all
// native dependencies; absent configuration fails instead of silently reducing
// this qualification to mocked ports. The surrounding runner starts and stops
// the isolated authorities and provides separately scoped disposable credentials.
//
// HTTP registration establishes one local owner before the real browser opens
// the built frontend through the production SPA middleware. Browser execution
// receives argv as JSON without a shell. After its independent login and logout,
// a production Identity lifecycle command suspends the account, and the original
// HTTP cookie must immediately fail fresh admission. Re-enabling the account
// requires a new real provider authentication after that cutoff before closure
// can withdraw a separate live cookie. Terminal delivery then persists the local
// admission fence before reporting repair-required, and exact replay retains that
// fence. These tests qualify ordinary TEST admission and terminal participation;
// product cleanup and independent continuity remain separate obligations.
// Local logout also races a second independently composed BFF HTTP listener
// using the same real PostgreSQL fixture. Its actual Identity status response
// is held until the first BFF commits logout and a loopback proxy loses that
// successful response. Both listeners run in this one Go test process.
// Browser negatives replay the consumed callback and close an owned TEST proxy.
// The real authority stays running; recovery retains the original cookie expiry.
// Terminal reporting also loses a real successful response after an independent
// public repair read confirms the committed outcome and PostgreSQL retains the
// local fence. A newly composed terminal client then recovers that same state.
// A separate new ordinary login receives a short disposable token before native
// session deletion without notification. Workload ACTIVE observations continue,
// while the original proof and cookie deadline remain fixed until the BFF denies it.
//
// The joint-browser entry shares the same BFF startup and embedded frontend.
// Its separate runner owns one provider session across GetTok and ReviewRouter,
// and supplies no cookie or identity projection. A private two-record child
// protocol starts actual GetTok lifecycle intake only after the two callbacks
// commit. Both original local sessions must then reject the producer's real
// suspension before their unchanged expiry deadlines.

// centralNativeBFF retains the real host and observers for native browser tests.
// The test owns database and listener cleanup through t.Cleanup; returned fields
// share the same migrated database, immutable configuration and local graph.
type centralNativeBFF struct {
	database *sql.DB                          // isolated migrated fixture database
	client   *dbent.Client                    // same database entity reader
	config   *config.Config                   // immutable TEST authority configuration
	origin   *url.URL                         // real local BFF origin
	issuer   *url.URL                         // common provider realm URL
	central  *identityhttp.CentralHandler     // original real BFF composition
	replica  *identityhttp.CentralHandler     // independent same-database BFF composition
	guards   identityhttp.AuthRouteMiddleware // existing TEST HTTP guard composition
}

// centralNativeIdentityProxy owns finite TEST authority-network interruption.
// Its mutex serializes transitions and cleanup; requests cannot select the target.
// Closing this listener leaves the real upstream server and its state intact.
// server and served retain one listener generation until its termination is
// observed; server becomes nil only after that observation. phase changes under
// the same mutex, including pending states that prevent uncertain action replay.
type centralNativeIdentityProxy struct {
	mu        sync.Mutex      // serializes transitions and cleanup
	origin    string          // exact TEST control origin
	address   string          // retained loopback listener address
	proxy     http.Handler    // actual authority forwarding handler
	transport *http.Transport // owned upstream connection pool
	server    *http.Server    // owned listener server, nil while disconnected
	served    chan error      // current Serve completion channel
	phase     string          // finite controller transition state
}

// centralNativeProviderReport carries a closed, credential-free provider control result.
type centralNativeProviderReport struct {
	Action            string `json:"nativeProviderSessionControl"` // completed disposable fixture action
	LifetimeSeconds   int    `json:"lifetimeSeconds"`              // selected TEST token duration
	Notification      string `json:"notification"`                 // observed notification destination state
	ReceiptSHA256     string `json:"receiptSha256"`                // digest of the unchanged authority receipt
	ProofValidUntilMS int64  `json:"proofValidUntilMs"`            // original authority proof expiry in milliseconds
}

// centralNativeProviderFailure is the only command failure metadata allowed in public test logs.
type centralNativeProviderFailure struct {
	Version      int    `json:"nativeProviderControlFailure"` // exact diagnostic contract version
	Action       string `json:"action"`                       // one requested disposable action
	Stage        string `json:"stage"`                        // fixed fixture checkpoint
	HTTPStatus   *int   `json:"httpStatus"`                   // zero or a bounded HTTP status
	SessionCount *int   `json:"sessionCount"`                 // unknown, exact small count, or capped overflow
	ReceiptCount *int   `json:"receiptCount"`                 // unknown, zero, one, or at least two
	AfterDelete  *bool  `json:"afterDelete"`                  // successful deletion response was observed
}

// centralNativeSession is the browser-safe bootstrap projection used by assertions.
type centralNativeSession struct {
	User struct {
		ID      int64   `json:"id"`      // retained local account identifier
		Balance float64 `json:"balance"` // local funds unaffected by authentication
	} `json:"user"` // existing product profile shape
	CSRFToken string    `json:"csrf_token"` // separate browser request binding
	ExpiresAt time.Time `json:"expires_at"` // fixed human authentication deadline
	AuthMode  string    `json:"auth_mode"`  // explicit opaque-cookie mode
}

// centralNativeClosureLogin retains one real login and its observed authority admission.
type centralNativeClosureLogin struct {
	// client, bootstrap and completion describe the same completed real login.
	// The closure assertions retain its original authority facts and deadlines;
	// cookies and session evidence remain private to this disposable fixture.
	client     *http.Client                    // isolated real browser cookie jar
	bootstrap  centralNativeSession            // browser-safe authenticated session projection
	completion identity.CentralLoginCompletion // captured pre-closure admission and ownership
}

// centralNativeClosureWitness carries only observed persistence times and a bounded failure.
type centralNativeClosureWitness struct {
	// The proxy publishes these observations together before aborting its response.
	// A non-nil failure prevents intentional loss from supplying a positive witness.
	recordedAt time.Time // original committed local closure fence timestamp
	revokedAt  time.Time // original withdrawal time of the same live session
	err        error     // fixed diagnostic when a required observation is absent
}

// centralNativeStatusBarrier delays only a completed production authority read.
// The independent authentication flow still owns every database and admission
// decision; the fixture neither creates nor changes the returned status evidence.
type centralNativeStatusBarrier struct {
	identity.CentralIdentityAuthority                                     // real resolver and status transport
	observed                          chan identity.CentralStatusEvidence // completed authoritative observation
	release                           chan struct{}                       // logout has durably completed
}

// centralNativeOutput bounds child diagnostics while keeping the pipe writable.
type centralNativeOutput struct {
	data     []byte // retained prefix for an explicitly bounded native report
	exceeded bool   // whether any child output exceeded the report limit
}

// GetAccountStatus obtains a real response before announcing the ordering
// barrier. Cancellation ends either wait, and releasing the barrier returns the
// original evidence without resetting its observation time or authority deadline.
func (b *centralNativeStatusBarrier) GetAccountStatus(ctx context.Context, account identity.CentralAccountReference) (identity.CentralStatusEvidence, error) {
	status, err := b.CentralIdentityAuthority.GetAccountStatus(ctx, account)
	if err != nil {
		return identity.CentralStatusEvidence{}, err
	}
	select {
	case b.observed <- status:
	case <-ctx.Done():
		return identity.CentralStatusEvidence{}, ctx.Err()
	}
	select {
	case <-b.release:
		return status, nil
	case <-ctx.Done():
		return identity.CentralStatusEvidence{}, ctx.Err()
	}
}

// Write retains at most eight KiB while acknowledging every input byte to the
// child's output pipe. Returning the original length allows the process to
// finish even after the retained report limit is exceeded, instead of blocking
// cancellation on an unread stream. The exceeded flag prevents that truncated
// prefix from being accepted as a complete success report. Callers inspect
// only validated fields and never copy arbitrary retained diagnostics into
// test logs.
func (o *centralNativeOutput) Write(data []byte) (int, error) {
	remaining := max(0, 8192-len(o.data))
	o.data = append(o.data, data[:min(remaining, len(data))]...)
	o.exceeded = o.exceeded || len(data) > remaining
	return len(data), nil
}

// TestCentralNativeBFFCookieFlow runs a real callback, browser, local
// ownership, revocation and terminal closure chain. It requires
// integration,native_identity,embed after building the frontend and rejects
// absent native dependencies instead of skipping qualification.
func TestCentralNativeBFFCookieFlow(t *testing.T) {
	fixture := centralNativeStartBFF(t, nil)
	db, client, cfg := fixture.database, fixture.client, fixture.config
	origin, issuer := fixture.origin, fixture.issuer
	central, replica, guards := fixture.central, fixture.replica, fixture.guards
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	httpClient := &http.Client{Jar: jar, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Log(`{"nativeGetTokStage":"bff-started"}`)
	centralNativeLogin(t, httpClient, origin, issuer, identity.CentralIntentLogin, "account_not_linked")
	t.Log(`{"nativeGetTokStage":"unbound-login-rejected"}`)
	centralNativeLogin(t, httpClient, origin, issuer, identity.CentralIntentRegister, "")
	t.Log(`{"nativeGetTokStage":"registration-completed"}`)
	response, body := centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", "")
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "no-store", response.Header.Get("Cache-Control"))
	var first centralNativeSession
	centralNativeDecode(t, body, &first)
	require.Equal(t, "central", first.AuthMode)
	require.Positive(t, first.User.ID)
	require.Equal(t, float64(17), first.User.Balance)
	require.Len(t, first.CSRFToken, 64)
	require.WithinDuration(t, time.Now(), first.ExpiresAt, identity.CentralAdmissionBudget)
	// A persisted grant forces both profile endpoints to hydrate related state;
	// comparing empty new-user profiles alone would miss a missing grant reader.
	group, err := client.Group.Create().SetName("native-central-profile").SetIsExclusive(true).Save(t.Context())
	require.NoError(t, err)
	_, err = client.UserAllowedGroup.Create().SetUserID(first.User.ID).SetGroupID(group.ID).Save(t.Context())
	require.NoError(t, err)
	response, body = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", first.CSRFToken)
	require.Equal(t, http.StatusOK, response.StatusCode)
	var bootstrap struct {
		User map[string]any `json:"user"` // complete existing profile response projection
	}
	centralNativeDecode(t, body, &bootstrap)
	grants, ok := bootstrap.User["allowed_groups"].([]any)
	require.True(t, ok, "session bootstrap must retain hydrated local group grants")
	require.Equal(t, []any{float64(group.ID)}, grants)
	response, body = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/me", "", "", first.CSRFToken)
	require.Equal(t, http.StatusOK, response.StatusCode)
	var profile map[string]any
	centralNativeDecode(t, body, &profile)
	bootstrapJSON, err := json.Marshal(bootstrap.User)
	require.NoError(t, err)
	profileJSON, err := json.Marshal(profile)
	require.NoError(t, err)
	require.True(t, bytes.Equal(bootstrapJSON, profileJSON), "central bootstrap and current-user profile must agree")
	response, _ = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/me", "", "", "")
	require.Equal(t, http.StatusForbidden, response.StatusCode, "an old legacy tab must not adopt another tab's cookie implicitly")
	response, _ = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", strings.Repeat("a", 64))
	require.Equal(t, http.StatusForbidden, response.StatusCode)
	response, _ = centralNativeRequest(t, httpClient, http.MethodPost, origin.String()+"/api/v1/auth/central/logout", "{}", origin.String(), "")
	require.Equal(t, http.StatusForbidden, response.StatusCode)
	response, _ = centralNativeRequest(t, httpClient, http.MethodPost, origin.String()+"/api/v1/auth/central/logout", "{}", "https://other.example.invalid", first.CSRFToken)
	require.Equal(t, http.StatusForbidden, response.StatusCode)
	centralNativeConcurrentLogout(t, httpClient, origin, first, replica, guards)
	response, _ = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/me", "", "", first.CSRFToken)
	require.Equal(t, http.StatusUnauthorized, response.StatusCode)
	t.Log(`{"nativeGetTokStage":"logout-revocation-verified"}`)
	t.Log(`{"nativeGetTokStage":"provider-native-logout-start"}`)
	centralNativeProviderLogout(t, db, central.Flow, origin, first)
	centralNativeLogin(t, httpClient, origin, issuer, identity.CentralIntentLogin, "")
	response, body = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", "")
	require.Equal(t, http.StatusOK, response.StatusCode)
	var next centralNativeSession
	centralNativeDecode(t, body, &next)
	require.Equal(t, first.User.ID, next.User.ID)
	require.Equal(t, first.User.Balance, next.User.Balance)
	require.NotEqual(t, first.CSRFToken, next.CSRFToken)
	t.Log(`{"nativeGetTokStage":"owner-preserved"}`)
	t.Log(`{"nativeGetTokStage":"browser-start"}`)
	beforeBrowser := centralNativeBrowserCensus(t, db)
	centralNativeCommand(t, "GETTOK_NATIVE_BROWSER_COMMAND")
	afterBrowser := centralNativeBrowserCensus(t, db)
	require.Equal(t, beforeBrowser[:2], afterBrowser[:2], "browser negatives must preserve owner and binding counts")
	require.Equal(t, beforeBrowser[2]+1, afterBrowser[2], "one browser login must issue exactly one session")
	t.Log(`{"nativeGetTokStage":"browser-completed"}`)
	// The browser owns another session. Its logout must not revoke this client.
	response, _ = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/me", "", "", next.CSRFToken)
	require.Equal(t, http.StatusOK, response.StatusCode)
	var accountID, incarnation string
	var revision uint64
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT account_id,authority_incarnation,(status_evidence->>'Revision')::bigint FROM central_identity_bindings WHERE local_user_id=$1", next.User.ID).Scan(&accountID, &incarnation, &revision))
	require.Positive(t, revision)
	lifecycleContext, finishLifecycle := centralNativePrepareLifecycle(t, db, central.Flow, cfg.CentralIdentity, httpClient, origin, next, identity.CentralAccountReference{AccountID: accountID, AuthorityIncarnation: incarnation}, revision)
	centralNativeCommandContext(t, lifecycleContext, "GETTOK_NATIVE_LIFECYCLE_COMMAND", accountID, incarnation, "suspend", strconv.FormatUint(revision, 10))
	finishLifecycle()
	// Bound the entire response interval by the original session deadline so
	// an expiry rejection cannot masquerade as an observed central suspension.
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(next.ExpiresAt), "session must remain outside the expiry margin before the suspension request")
	response, _ = centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/me", "", "", next.CSRFToken)
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(next.ExpiresAt), "session must remain outside the expiry margin after the suspension response")
	require.Equal(t, http.StatusUnauthorized, response.StatusCode, "fresh central suspension must invalidate the original BFF cookie")
	t.Log(`{"nativeGetTokStage":"central-revocation-verified"}`)
	var preservedBalance float64
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT balance FROM users WHERE id=$1 AND central_managed", first.User.ID).Scan(&preservedBalance))
	require.Equal(t, first.User.Balance, preservedBalance)
	centralNativeClosure(t, db, central.Flow, cfg.CentralIdentity, next)
	t.Log("native GetTok BFF, browser, Keycloak, Identity HTTP, ownership, suspension and terminal closure checks passed")
}

// centralNativeBrowserCensus reads owner, binding and session counts from real storage.
// Snapshots around the sole browser command distinguish its one legitimate login
// from additional ownership or issuance during callback replay and network refusal.
func centralNativeBrowserCensus(t *testing.T, db *sql.DB) [3]int {
	t.Helper()
	var result [3]int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM users),
 (SELECT count(*) FROM central_identity_bindings),
 (SELECT count(*) FROM central_identity_sessions)`).Scan(&result[0], &result[1], &result[2]))
	return result
}

// TestCentralJointBrowserSSO serves the same real BFF to the cross-product
// browser owner. Both actual callbacks complete before lifecycle intake starts,
// and the child must prove shared provider SSO without another upstream authentication.
// GETTOK_NATIVE_JOINT_PROVIDER selects the GitHub or Google broker fixture;
// an empty value retains the generic Keycloak authentication scenario.
func TestCentralJointBrowserSSO(t *testing.T) {
	provider := os.Getenv("GETTOK_NATIVE_JOINT_PROVIDER")
	require.True(t, provider == "" || provider == "github" || provider == "google", "joint TEST provider must be empty, github or google")
	var providers []string
	if provider != "" {
		providers = []string{provider}
	}
	fixture := centralNativeStartBFF(t, providers)
	centralNativeJointBrowser(t, fixture)
}

// centralNativeStartBFF builds the real native host with a freshly migrated
// database and embedded frontend. Its callers provide the existing disposable
// authority and broker configuration, and cannot replace authentication handlers.
// The ordinary native scenario passes no advertised aliases; the joint scenario
// supplies its bounded provider selection to the production central configuration.
//
// Both native scenarios share this startup so cookie, registration, SPA and
// resource cleanup behavior remain the same. Test cleanup stops the listener
// before the database fixture releases storage; a second real BFF composition
// remains available to the original concurrent-logout assertions.
func centralNativeStartBFF(t *testing.T, providers []string) centralNativeBFF {
	t.Helper()
	t.Log(`{"nativeGetTokStage":"setup"}`)
	require.True(t, web.HasEmbeddedFrontend(), "native browser qualification requires the embed build tag and real frontend dist")
	origin := centralNativeLoopbackURL(t, "GETTOK_NATIVE_ORIGIN")
	identityURL := centralNativeLoopbackURL(t, "GETTOK_NATIVE_IDENTITY_URL")
	issuer := centralNativeLoopbackURL(t, "IDENTITY_TEST_ISSUER")
	identityNetwork := newCentralNativeIdentityProxy(t, identityURL, origin.String())
	adminDSN := centralNativeRequired(t, "GETTOK_NATIVE_DATABASE_URL")
	t.Setenv("TOKENROUTER_TEST_POSTGRES_DSN", adminDSN)
	// The database fixture validates loopback and *_test before creating its own
	// randomly named database. It never migrates or drops the supplied admin DB.
	db := postgrescontainer.New(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repository := settingspostgres.NewSettingRepository(client)
	for key, value := range map[string]string{
		"registration_enabled": "true", "force_email_on_third_party_signup": "true",
		"email_verify_enabled": "false", "invitation_code_enabled": "false",
		"promo_code_enabled": "false", "login_agreement_enabled": "false",
		"turnstile_enabled": "false", "tencent_captcha_enabled": "false", "aliyun_captcha_enabled": "false",
		"backend_mode_enabled": "false", "site_name": "GetTok native qualification",
		"default_balance": "17", "default_concurrency": "2",
		"auth_source_default_oidc_balance": "17", "auth_source_default_oidc_concurrency": "2",
		"auth_source_default_oidc_grant_on_signup": "true",
	} {
		require.NoError(t, repository.Set(t.Context(), key, value))
	}
	cfg := &config.Config{Timezone: "UTC", CentralIdentity: authconfig.CentralIdentityConfig{
		Enabled: true, TestLoopback: true, Origin: origin.String(), APIURL: "http://" + identityNetwork.address, IssuerURL: issuer.String(),
		AuthorityIncarnation: "keycloak-test-v1", ConsumerID: "gettok", ProviderName: "Agent Teams TEST",
		ClientID: "gettok-test-bff", ClientSecret: centralNativeRequired(t, "IDENTITY_TEST_CLIENT_SECRET"),
		WorkloadClientID: "gettok-test-workload", WorkloadClientSecret: centralNativeRequired(t, "IDENTITY_TEST_WORKLOAD_SECRET"),
		ClosureEnabled: true, TerminalClientID: "gettok-test-terminal",
		TerminalClientSecret:    centralNativeRequired(t, "IDENTITY_TEST_TERMINAL_SECRET"),
		LifecycleBrokerURL:      centralNativeRequired(t, "GETTOK_NATIVE_NATS_URL"),
		LifecycleBrokerUser:     centralNativeRequired(t, "GETTOK_NATIVE_NATS_USER"),
		LifecycleBrokerPassword: centralNativeRequired(t, "GETTOK_NATIVE_NATS_PASSWORD"),
		LifecycleStream:         centralNativeRequired(t, "GETTOK_NATIVE_NATS_STREAM"),
		LifecycleDurable:        centralNativeRequired(t, "GETTOK_NATIVE_NATS_DURABLE"),
	}}
	cfg.CentralIdentity.Providers = providers
	cfg.UserDefaults.Balance, cfg.UserDefaults.Concurrency = 17, 2
	cfg.Auth.JWT.Secret, cfg.Auth.JWT.AccessTokenTTLMinutes = strings.Repeat("native-only-", 4), 60
	cfg.Site.FrontendURL = origin.String()
	require.NoError(t, cfg.CentralIdentity.Validate())
	usersRepository := identitypostgres.NewUserStore(client, db)
	authSettings := newUserBindingSettings(repository, cfg)
	graph := provideIdentityAuthGraph(client, usersRepository, nil, nil, cfg, authSettings, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	users := newUserProfileCore(t, usersRepository)
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	cipher, err := cryptoinfra.NewAESEncryptor(key)
	require.NoError(t, err)
	store := settings.New(repository)
	backend := provideBackendMode(store)
	central := provideCentralIdentity(cfg, db, graph, users, authSettings, backend, nil, cipher)
	replica := provideCentralIdentity(cfg, db, graph, users, authSettings, backend, nil, cipher)
	public := provideSitePublic(store, provideOAuthSettings(store, cfg), cfg, timezone.NewCalendar(time.UTC))
	runtime := identityHTTPSettings{identityAuthSettings: authSettings, BackendMode: backend, public: public}
	publicHTTP := provideSitePublicHTTP(public, BuildInfo{Version: "native-identity-test"})
	frontend, err := web.NewFrontendServer(public)
	require.NoError(t, err)
	engine := gin.New()
	engine.POST("/__native/identity-network/:action", identityNetwork.control)
	require.NoError(t, engine.SetTrustedProxies(nil))
	engine.Use(gin.Recovery(), middleware.Locale(func() string { return "en" }), middleware.SecurityHeaders(httpconfig.CSPConfig{Enabled: true}, nil), frontend.Middleware())
	v1 := engine.Group("/api/v1")
	// The native fixture selects disabled anonymous challenge/rate policy only;
	// every Identity, provider, ownership and cookie operation is the real adapter.
	pass := func(c *gin.Context) { c.Next() }
	guards := identityhttp.AuthRouteMiddleware{Audit: pass, BackendAuth: identityhttp.BackendModeAuthGuard(backend), Limit: func(string, int, time.Duration) gin.HandlerFunc { return pass }}
	identityhttp.RegisterCentralAuthenticationRoutes(v1, central, guards)
	v1.GET("/settings/public", publicHTTP.GetPublicSettings)
	sessions := identityhttp.NewSessionHandler(graph.Core, users, runtime, nil, nil, nil, identityhttp.SessionHTTPOptions{BackendMode: runtime.ReadBackendMode})
	legacy := identityhttp.JWTAuth(graph.Core, users, users, authSettings, nil)
	v1.GET("/auth/me", central.Wrap(legacy, false), identityhttp.BackendModeUserGuard(backend), sessions.GetCurrentUser)
	v1.POST("/auth/logout", central.Logout)
	listener, err := net.Listen("tcp", origin.Host)
	require.NoError(t, err)
	server := &http.Server{Handler: engine, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second}
	served := make(chan error, 1)
	// Stop the listener before fixture database cleanup and observe the serving
	// goroutine's final result, so successful assertions cannot hide an abandoned server.
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, server.Shutdown(ctx))
		require.ErrorIs(t, <-served, http.ErrServerClosed)
	})
	return centralNativeBFF{
		database: db, client: client, config: cfg, origin: origin, issuer: issuer,
		central: central, replica: replica, guards: guards,
	}
}

// newCentralNativeIdentityProxy starts a forwarder to the validated real TEST authority.
// Cleanup closes only this listener and its connections. No production endpoint,
// authority process or persisted authority state is selected by browser input.
// Ordinary requests keep their real generated Connect exchange with the configured
// authority. The fixture validates both URLs before construction and retains this
// resource until the BFF listener has stopped. Its private upstream pool is released
// with the proxy, leaving no independent connection owner after fixture cleanup.
func newCentralNativeIdentityProxy(t *testing.T, target *url.URL, origin string) *centralNativeIdentityProxy {
	t.Helper()
	transport := &http.Transport{ResponseHeaderTimeout: 5 * time.Second}
	forward := httputil.NewSingleHostReverseProxy(target)
	forward.Transport = transport
	// Proxy transport errors can contain request diagnostics. Preserve HTTP failure
	// behavior while keeping their arbitrary text out of the native test report.
	forward.ErrorLog = log.New(io.Discard, "", 0)
	proxy := &centralNativeIdentityProxy{origin: origin, address: "127.0.0.1:0", proxy: forward, transport: transport, phase: "connected"}
	require.NoError(t, proxy.start())
	t.Cleanup(func() {
		proxy.mu.Lock()
		defer proxy.mu.Unlock()
		require.True(t, proxy.disconnect() == nil, "owned TEST authority proxy must close completely")
		transport.CloseIdleConnections()
	})
	return proxy
}

// control admits one disconnect followed by one same-address restoration.
// Only the fixed TEST Origin, no-cookie, bodyless requests qualify. Pending
// states precede effects, so failures and duplicate calls cannot silently replay
// an uncertain transition; a successful response follows complete socket shutdown
// or listener binding. The target and authentication response are never replaced.
// The same mutex prevents cleanup from consuming the serving result while a
// control transition waits for it. Failure leaves its pending phase intact so
// subsequent requests cannot manufacture a successful recovery acknowledgement.
func (p *centralNativeIdentityProxy) control(c *gin.Context) {
	if c.GetHeader("Origin") != p.origin || c.GetHeader("Cookie") != "" || c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" {
		c.Status(http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var err error
	switch {
	case c.Param("action") == "disconnect" && p.phase == "connected":
		p.phase = "disconnect-requested"
		err = p.disconnect()
		if err == nil {
			p.phase = "disconnected"
		}
	case c.Param("action") == "restore" && p.phase == "disconnected":
		p.phase = "restore-requested"
		err = p.start()
		if err == nil {
			p.phase = "restored"
		}
	default:
		c.Status(http.StatusConflict)
		return
	}
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"phase": p.phase})
}

// start binds the retained proxy address and owns its serving goroutine.
// The caller holds mu after construction. Binding fails directly, without an
// alternate address or retry disguising a failed recovery transition.
// A successful bind reserves the same TCP address before acknowledgement, while
// the server owns subsequent request acceptance. Each start allocates a separate
// completion channel; disconnect must consume that listener's result before a
// restored generation can replace the server and observation fields.
func (p *centralNativeIdentityProxy) start() error {
	listener, err := net.Listen("tcp", p.address)
	if err != nil {
		return err
	}
	p.address = listener.Addr().String()
	p.server = &http.Server{Handler: p.proxy, ReadHeaderTimeout: 5 * time.Second}
	p.served = make(chan error, 1)
	server, served := p.server, p.served
	// Each listener publishes to its own buffered completion channel, preventing
	// recovery from replacing the shutdown observer before Serve has actually ended.
	go func() { served <- server.Serve(listener) }()
	return nil
}

// disconnect closes owned active connections and observes listener termination.
// The caller holds mu; nil means already disconnected. Acknowledgement follows
// Serve completion, so an old connection cannot supply successful authentication
// during the intended network outage. Cleanup waits at most five seconds.
// Immediate Close also terminates existing keepalive connections instead of
// allowing them to bypass the disconnected listener. The caller owns the finite
// phase change; this method clears only an observed terminated server and its
// upstream idle connections, without stopping or resetting the real authority.
func (p *centralNativeIdentityProxy) disconnect() error {
	if p.server == nil {
		return nil
	}
	err := p.server.Close()
	select {
	case served := <-p.served:
		p.server = nil
		if !errors.Is(served, http.ErrServerClosed) {
			err = errors.Join(err, served)
		}
	case <-time.After(5 * time.Second):
		return errors.New("owned TEST proxy serving did not stop")
	}
	p.transport.CloseIdleConnections()
	return err
}

// centralNativeJointBrowser joins one reviewed browser child and real lifecycle
// intake without publishing private URLs, database names or session evidence.
// The child signals completed admission over its private stdout pipe; only then
// does this host start its existing production event subscriber and acknowledge
// readiness on stdin. This ordering keeps a prebinding event from deciding the
// positive browser case before the genuine callback commits.
//
// The browser uses the same context for both applications, controls the existing
// producer lifecycle command, and reports only closed result fields. A failed
// intake cancels the child, while cleanup joins both processes before fixture
// database disposal. The original native browser and lifecycle command owner
// remains unchanged for its separate qualification.
func centralNativeJointBrowser(t *testing.T, fixture centralNativeBFF) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	var argv []string
	require.True(t, json.Unmarshal([]byte(centralNativeRequired(t, "GETTOK_NATIVE_JOINT_BROWSER_COMMAND")), &argv) == nil, "joint browser command must be valid private configuration")
	require.NotEmpty(t, argv)
	require.True(t, filepath.IsAbs(argv[0]), "joint browser executable must have an absolute path")
	var databaseName string
	require.True(t, fixture.database.QueryRowContext(ctx, "SELECT current_database()").Scan(&databaseName) == nil, "joint browser database owner must be readable")
	require.NotEmpty(t, databaseName)
	command := exec.CommandContext(ctx, argv[0], argv[1:]...)
	command.Env = append(os.Environ(), "GETTOK_JOINT_DATABASE_NAME="+databaseName)
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 5 * time.Second
	stdout, err := command.StdoutPipe()
	require.True(t, err == nil, "joint browser private IO must succeed")
	stdin, err := command.StdinPipe()
	require.True(t, err == nil, "joint browser private IO must succeed")
	var diagnostic centralNativeOutput
	command.Stderr = &diagnostic
	require.True(t, command.Start() == nil, "joint browser child must start")
	waited := false
	// A failed protocol assertion still interrupts and joins the real browser
	// child before t.Cleanup can close its BFF listener or database.
	t.Cleanup(func() {
		cancel()
		if !waited {
			_ = command.Wait()
		}
	})
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 1024), 8192)
	require.True(t, lines.Scan(), "joint browser must complete both real admissions")
	require.True(t, lines.Err() == nil, "joint browser private protocol must remain readable")
	require.True(t, lines.Text() == "{\"jointBrowser\":\"admitted\"}", "joint browser must emit the closed admission record")

	cfg := fixture.config.CentralIdentity
	composition := centralNativeEventClient(t, ctx, fixture.central.Flow, cfg, provider.CentralEventBrokerOptions{
		ServerURL: cfg.LifecycleBrokerURL, User: cfg.LifecycleBrokerUser, Password: cfg.LifecycleBrokerPassword,
		Stream: cfg.LifecycleStream, Durable: cfg.LifecycleDurable, ConsumerID: cfg.ConsumerID,
		AuthorityIncarnation: cfg.AuthorityIncarnation, TestLoopback: cfg.TestLoopback,
	})
	consumed := make(chan error, 1)
	// Intake uses the production subscriber after both callbacks have committed.
	// Its first real failure cancels the browser instead of hiding behind a later
	// timeout; normal scenario shutdown cancels and joins the bounded pull.
	go func() {
		for {
			_, consumeErr := composition.subscriber.ConsumeNext(ctx)
			if consumeErr != nil {
				if ctx.Err() != nil {
					consumed <- nil
				} else {
					consumed <- consumeErr
					cancel()
				}
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		centralNativeCloseEvents(t, composition)
		select {
		case consumeErr := <-consumed:
			require.True(t, consumeErr == nil, "joint lifecycle intake must settle without a private transport failure")
		case <-time.After(5 * time.Second):
			t.Fatal("joint lifecycle intake did not settle during cleanup")
		}
	})
	_, err = io.WriteString(stdin, "{\"jointHost\":\"intake-ready\"}\n")
	require.True(t, err == nil, "joint browser private IO must succeed")
	require.True(t, stdin.Close() == nil, "joint browser intake barrier must close")
	require.True(t, lines.Scan(), "joint browser must report completed cross-product assertions")
	require.True(t, lines.Err() == nil, "joint browser private protocol must remain readable")
	var report map[string]any
	require.True(t, json.Unmarshal(lines.Bytes(), &report) == nil, "joint browser must emit valid result JSON")
	require.True(t, len(report) == 9, "joint browser result must contain exactly nine fields")
	stage, validStage := report["jointBrowser"].(string)
	require.True(t, validStage && stage == "passed", "joint browser must report the closed passed stage")
	// The broker fixture authorizes without a password form. Its native exchange
	// witness replaces the credential-entry count while the generic case retains
	// its original browser credential assertion.
	entryField := "credentialEntries"
	if len(cfg.Providers) == 1 && (cfg.Providers[0] == "github" || cfg.Providers[0] == "google") {
		entryField = "brokerAuthentications"
	}
	entries, validEntries := report[entryField].(float64)
	require.True(t, validEntries && entries == 1, "joint browser must complete exactly one upstream authentication")
	for _, property := range []string{
		"twoApplications", "sameAccount", "separateLocalSessions",
		"localLogoutIsolation", "lifecycleDenialBeforeExpiry",
		"noExternalRequests", "noPageErrors",
	} {
		qualified, valid := report[property].(bool)
		require.True(t, valid && qualified, "joint browser must qualify "+property)
	}
	require.False(t, lines.Scan(), "joint browser must emit exactly two closed protocol records")
	require.True(t, lines.Err() == nil, "joint browser private protocol must remain readable")
	err = command.Wait()
	waited = true
	require.True(t, err == nil, "joint browser failed; private diagnostics are withheld")
	require.False(t, diagnostic.exceeded, "joint browser diagnostics must remain bounded")
	require.True(t, ctx.Err() == nil, "joint browser must finish within its original deadline")
	t.Log("{\"nativeGetTokJointBrowser\":\"passed\"}")
}

// centralNativeProviderLogout qualifies a lost native-session notification
// against one newly issued ordinary cookie. Only this disposable client's token
// lifetime is shortened before the fresh login, then immediately restored with
// readback; the original signed expiry and every persisted session field stay
// immutable. Removing the captured provider session does not change account
// eligibility, so actual workload reads must remain ACTIVE across that expiry.
//
// The final HTTP request explicitly replays the same server-issued cookie after
// its browser expiry. This distinguishes the BFF's finite authentication boundary
// from a cookie jar silently dropping an expired value. All waits derive from
// actual issued timestamps and cancellation, without changing the production clock.
func centralNativeProviderLogout(t *testing.T, db *sql.DB, flow *identity.CentralFlow, origin *url.URL, previous centralNativeSession) {
	t.Helper()
	// Bound this additional case inside the unchanged native test budget.
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	// Register restoration before attempting the mutation: a lost command response
	// may hide a committed TEST setting, and cleanup must still remove only it.
	restored := false
	t.Cleanup(func() {
		if !restored {
			cleanupContext, cleanupCancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cleanupCancel()
			centralNativeProviderControl(t, cleanupContext, "restore")
		}
	})
	centralNativeProviderControl(t, ctx, "shorten")
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	// Use the existing native request limits on a case-owned transport, so new
	// proof-window reads cannot retain another fixture's pooled connections.
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, MaxIdleConns: 2, IdleConnTimeout: 10 * time.Second}
	// Both clients share only this owned transport. Closing its idle connections
	// after the case leaves the surrounding browser and other native sessions alone.
	defer transport.CloseIdleConnections()
	redirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	browser := &http.Client{Jar: jar, Transport: transport, Timeout: 15 * time.Second, CheckRedirect: redirect}
	retained := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: redirect}
	issuer, err := url.Parse(flow.Options.OIDC.IssuerURL)
	require.NoError(t, err)
	loginStarted := time.Now().UTC()
	centralNativeLoginContext(t, ctx, browser, origin, issuer, identity.CentralIntentLogin, "")
	centralNativeProviderControl(t, ctx, "restore")
	restored = true
	var cookie *http.Cookie
	for _, value := range jar.Cookies(origin) {
		if value.Name == "gettok-central-test" {
			cookie = &http.Cookie{Name: value.Name, Value: value.Value}
		}
	}
	require.NotNil(t, cookie)
	issued, err := flow.Store.ReadSession(ctx, identity.CentralSecretDigest(cookie.Value))
	require.NoError(t, err)
	require.Equal(t, previous.User.ID, issued.LocalUserID)
	require.Nil(t, issued.RevokedAt)
	// The provider selected thirty TEST seconds at issuance. This upper bound
	// detects a missing override; the lower margin keeps the pre-expiry witness useful.
	require.True(t, issued.ExpiresAt.After(time.Now().Add(identity.CentralClockUncertainty+10*time.Second)))
	require.True(t, !issued.ExpiresAt.After(loginStarted.Add(35*time.Second)))
	require.True(t, !issued.Admission.ValidUntil.After(loginStarted.Add(35*time.Second)))
	require.True(t, !issued.ExpiresAt.After(issued.Admission.ValidUntil))
	var subject string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT subject FROM central_identity_bindings WHERE local_user_id=$1 AND issuer=$2 AND account_id=$3 AND authority_incarnation=$4", issued.LocalUserID, issuer.String(), issued.Account.AccountID, issued.Account.AuthorityIncarnation).Scan(&subject))
	started := time.Now().UTC()
	initial, err := flow.Authority.GetAccountStatus(ctx, issued.Account)
	require.NoError(t, err)
	require.NoError(t, identity.ValidateCentralStatus(flow.Options.Policy, initial, started, time.Now().UTC()))
	require.Equal(t, identity.CentralEligibilityActive, initial.Eligibility)
	require.Equal(t, issued.SecurityEpoch, initial.SecurityEpoch)
	require.Equal(t, issued.AttachmentGeneration, initial.AttachmentGeneration)
	response, body := centralNativeRequestContext(t, ctx, retained, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", "", cookie)
	require.Equal(t, http.StatusOK, response.StatusCode)
	var bootstrap centralNativeSession
	centralNativeDecode(t, body, &bootstrap)
	require.Equal(t, previous.User.ID, bootstrap.User.ID)
	require.Equal(t, previous.User.Balance, bootstrap.User.Balance)
	require.True(t, issued.ExpiresAt.Equal(bootstrap.ExpiresAt))
	deleted := centralNativeProviderControl(t, ctx, "logout", subject, issued.Admission.AuthoritySessionID, issued.Account.AccountID)
	require.Equal(t, issued.Admission.ValidUntil.UnixMilli(), deleted.ProofValidUntilMS)
	t.Log(`{"nativeGetTokStage":"provider-native-session-removed"}`)
	centralNativeActiveStatus(t, ctx, flow, issued, initial)
	response, _ = centralNativeRequestContext(t, ctx, retained, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", "", cookie)
	require.Equal(t, http.StatusOK, response.StatusCode, "native deletion without notification does not invent an account-wide revocation")
	// A second real read midway through the remaining admission interval proves
	// status refresh proceeds while the same issued authentication boundary remains fixed.
	remaining := time.Until(issued.ExpiresAt.Add(-identity.CentralClockUncertainty))
	require.Greater(t, remaining, 10*time.Second)
	centralNativeWaitUntil(t, ctx, time.Now().Add(remaining/2))
	centralNativeActiveStatus(t, ctx, flow, issued, initial)
	response, _ = centralNativeRequestContext(t, ctx, retained, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", "", cookie)
	require.Equal(t, http.StatusOK, response.StatusCode)
	// Wait through both original absolute fields, rather than requesting a new
	// grant or moving a fake clock. Fresh workload evidence remains independently live.
	centralNativeWaitUntil(t, ctx, issued.Admission.ValidUntil)
	centralNativeActiveStatus(t, ctx, flow, issued, initial)
	_, err = flow.Authenticate(ctx, cookie.Value)
	require.ErrorIs(t, err, identity.ErrCentralSessionExpired)
	response, _ = centralNativeRequestContext(t, ctx, retained, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", "", cookie)
	require.Equal(t, http.StatusUnauthorized, response.StatusCode, "the retained original cookie must fail while its account remains ACTIVE")
	current, err := flow.Store.ReadSession(ctx, issued.Digest)
	require.NoError(t, err)
	require.Equal(t, issued, current, "no local logout, proof renewal or session rewrite may supply this refusal")
	verified := centralNativeProviderControl(t, ctx, "verify", subject, issued.Admission.AuthoritySessionID, issued.Account.AccountID)
	require.Equal(t, deleted.ReceiptSHA256, verified.ReceiptSHA256)
	require.Equal(t, deleted.ProofValidUntilMS, verified.ProofValidUntilMS)
	var balance float64
	require.NoError(t, db.QueryRowContext(ctx, "SELECT balance FROM users WHERE id=$1 AND central_managed", previous.User.ID).Scan(&balance))
	require.Equal(t, previous.User.Balance, balance)
	require.NoError(t, ctx.Err())
	t.Log(`{"nativeGetTokProviderLogout":"passed","notification":"absent","workloadStatus":"fresh-active","originalProofAndSession":"unchanged","retainedCookie":"expired"}`)
}

// centralNativeActiveStatus requires genuine live workload evidence for the
// original account while preserving every issuance fence. Observation timestamps
// may advance, but the stored session and its authentication deadline must remain
// exactly equal to their values before the provider session was removed.
// Each observation uses its real request start and current clock when applying
// the production validator. The baseline supplies only comparison values; no
// constructed status is passed to authorization or written to storage.
func centralNativeActiveStatus(t *testing.T, ctx context.Context, flow *identity.CentralFlow, issued identity.CentralSession, initial identity.CentralStatusEvidence) {
	t.Helper()
	started := time.Now().UTC()
	status, err := flow.Authority.GetAccountStatus(ctx, issued.Account)
	require.NoError(t, err)
	require.NoError(t, identity.ValidateCentralStatus(flow.Options.Policy, status, started, time.Now().UTC()))
	require.Equal(t, identity.CentralEligibilityActive, status.Eligibility)
	require.Equal(t, initial.Account, status.Account)
	require.Equal(t, initial.ConsumerID, status.ConsumerID)
	require.Equal(t, initial.Revision, status.Revision)
	require.Equal(t, initial.SecurityEpoch, status.SecurityEpoch)
	require.Equal(t, initial.AttachmentGeneration, status.AttachmentGeneration)
	require.True(t, initial.AuthenticationCutoff.Equal(status.AuthenticationCutoff))
	require.True(t, initial.ReattachmentCutoff.Equal(status.ReattachmentCutoff))
	require.True(t, status.ObservedAt.After(initial.ObservedAt))
	require.True(t, status.ValidUntil.After(issued.Admission.ValidUntil), "fresh account evidence must outlive the original human proof")
	current, err := flow.Store.ReadSession(ctx, issued.Digest)
	require.NoError(t, err)
	require.Equal(t, issued, current)
}

// centralNativeWaitUntil waits only for an observed fixture deadline.
// Cancellation ends the wait, and a fixed upper bound rejects an accidental
// ordinary five-minute token instead of extending the native test's runtime.
// Both targets derive from the original issued window: a pre-expiry observation
// and its absolute endpoint. Timer completion only schedules the next real
// request; it neither fabricates authority evidence nor declares an authentication
// result. Cancellation fails the witness while the enclosing test still owns
// child restoration, HTTP connections and database cleanup.
func centralNativeWaitUntil(t *testing.T, ctx context.Context, deadline time.Time) {
	t.Helper()
	delay := time.Until(deadline)
	// Five seconds of measurement margin do not alter either persisted expiry.
	require.LessOrEqual(t, delay, 35*time.Second)
	if delay <= 0 {
		return
	}
	// Stop the owned timer on every return; only its recorded deadline or the
	// existing parent cancellation can release this real-time qualification wait.
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal("native provider horizon wait was cancelled")
	}
}

// centralNativeProviderControl invokes the producer's compiled TEST command
// and accepts only its bounded typed result. The command owns all Keycloak
// administration and readonly Identity receipt inspection; the consumer never
// implements those provider or storage protocols. A separate caller context
// allows restoration to finish after the test's ordinary context is cancelled.
//
// Cancellation interrupts and then joins the same child through WaitDelay.
// Complete stdout and stderr remain private because provider diagnostics can
// include credentials; only the closed result fields influence these assertions.
func centralNativeProviderControl(t *testing.T, parent context.Context, action string, details ...string) centralNativeProviderReport {
	t.Helper()
	require.Contains(t, []string{"shorten", "restore", "logout", "verify"}, action)
	var argv []string
	require.NoError(t, json.Unmarshal([]byte(centralNativeRequired(t, "GETTOK_NATIVE_PROVIDER_SESSION_COMMAND")), &argv))
	require.NotEmpty(t, argv)
	require.True(t, filepath.IsAbs(argv[0]))
	// The child owns fifteen seconds of provider IO. This outer deadline leaves
	// bounded shutdown time without granting a longer provider mutation window.
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	args := append(argv[1:], action)
	command := exec.CommandContext(ctx, argv[0], append(args, details...)...)
	command.Env = os.Environ()
	// Join the interrupted child before considering its report. Bounded pipe
	// cleanup prevents an abandoned CLI from supplying a successful fixture result.
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 5 * time.Second
	var output, diagnostic centralNativeOutput
	command.Stdout, command.Stderr = &output, &diagnostic
	err := command.Run()
	if err != nil {
		centralNativeLogProviderFailure(t, action, diagnostic)
	}
	require.True(t, err == nil, "native provider control failed; credential-bearing diagnostics are withheld")
	require.False(t, output.exceeded || diagnostic.exceeded)
	var report centralNativeProviderReport
	decoder := json.NewDecoder(bytes.NewReader(output.data))
	decoder.DisallowUnknownFields()
	require.NoError(t, decoder.Decode(&report))
	var trailing any
	require.ErrorIs(t, decoder.Decode(&trailing), io.EOF)
	require.Equal(t, action, report.Action)
	if action == "shorten" || action == "restore" {
		// Exact disposable-client values reject a silently widened TEST token lifetime.
		expected := 30
		if action == "restore" {
			expected = 300
		}
		require.Equal(t, expected, report.LifetimeSeconds)
		require.Empty(t, report.Notification)
		require.Empty(t, report.ReceiptSHA256)
		require.Zero(t, report.ProofValidUntilMS)
	} else {
		require.Zero(t, report.LifetimeSeconds)
		require.Equal(t, "not-configured", report.Notification)
		require.Regexp(t, "^[a-f0-9]{64}$", report.ReceiptSHA256)
		require.Positive(t, report.ProofValidUntilMS)
	}
	return report
}

// centralNativeLogProviderFailure reprojects a closed failure record without
// exposing the command's raw exception, identifiers, response bodies or tokens.
// A missing or malformed record leaves the original command failure unchanged.
func centralNativeLogProviderFailure(t *testing.T, action string, output centralNativeOutput) {
	t.Helper()
	if output.exceeded {
		return
	}
	var encodedRecord []byte
	prefix := []byte("IDENTITY_NATIVE_PROVIDER_CONTROL_FAILURE=")
	for line := range bytes.SplitSeq(output.data, []byte("\n")) {
		if !bytes.HasPrefix(line, prefix) {
			continue
		}
		if encodedRecord != nil || len(line)-len(prefix) > 1024 {
			return
		}
		encodedRecord = bytes.TrimPrefix(line, prefix)
	}
	if encodedRecord == nil {
		return
	}
	var report centralNativeProviderFailure
	decoder := json.NewDecoder(bytes.NewReader(encodedRecord))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&report) != nil {
		return
	}
	var trailing json.RawMessage
	if !errors.Is(decoder.Decode(&trailing), io.EOF) {
		return
	}
	if report.Version != 1 || report.Action != action || report.HTTPStatus == nil ||
		report.SessionCount == nil || report.ReceiptCount == nil || report.AfterDelete == nil {
		return
	}
	if (*report.HTTPStatus != 0 && (*report.HTTPStatus < 100 || *report.HTTPStatus > 599)) ||
		*report.SessionCount < -1 || *report.SessionCount > 33 || *report.ReceiptCount < -1 || *report.ReceiptCount > 2 {
		return
	}
	switch report.Stage {
	case "configuration", "admin-token", "client-lookup", "client-read",
		"client-policy", "lifetime-state", "lifetime-write", "lifetime-readback",
		"user-read", "sessions-read", "session-shape", "sessions-unique",
		"receipt-configuration", "receipt-query", "receipt-count", "receipt-proof",
		"restore-required", "session-present", "session-client", "session-other",
		"session-delete", "session-survivors", "session-absent", "arguments",
		"realm-profile":
	default:
		return
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		return
	}
	t.Log(string(encoded))
}

// centralNativeConcurrentLogout holds a genuine status response for a second
// independently composed BFF HTTP listener while the first BFF commits logout.
// A loopback proxy observes the successful HTTP response and committed row
// before aborting its downstream connection. The original cookie therefore
// remains in the client's jar, yet the resumed second listener must refuse it
// while its original proof is still live. Both listeners share real PostgreSQL
// within this Go process; their bounded cleanup precedes database teardown.
func centralNativeConcurrentLogout(t *testing.T, client *http.Client, origin *url.URL, first centralNativeSession, replica *identityhttp.CentralHandler, guards identityhttp.AuthRouteMiddleware) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	engine.Use(gin.Recovery(), middleware.Locale(func() string { return "en" }))
	identityhttp.RegisterCentralAuthenticationRoutes(engine.Group("/api/v1"), replica, guards)
	replicaClient, stopReplica := centralNativeLoopbackClient(t, ctx, client, origin, engine)
	defer stopReplica()
	response, body := centralNativeRequest(t, replicaClient, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", first.CSRFToken)
	require.Equal(t, http.StatusOK, response.StatusCode)
	var second centralNativeSession
	centralNativeDecode(t, body, &second)
	require.Equal(t, first, second, "the original cookie must authenticate at the independent HTTP listener")
	var secret string
	for _, cookie := range client.Jar.Cookies(origin) {
		if cookie.Name == "gettok-central-test" {
			secret = cookie.Value
		}
	}
	require.Len(t, secret, 64)
	initial, err := replica.Flow.Store.ReadSession(ctx, identity.CentralSecretDigest(secret))
	require.NoError(t, err)
	require.Equal(t, first.User.ID, initial.LocalUserID)
	require.True(t, first.ExpiresAt.Equal(initial.ExpiresAt))
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(initial.ExpiresAt))
	barrier := &centralNativeStatusBarrier{CentralIdentityAuthority: replica.Flow.Authority, observed: make(chan identity.CentralStatusEvidence, 1), release: make(chan struct{})}
	replica.Flow.Authority = barrier
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.String()+"/api/v1/auth/central/session", nil)
	require.NoError(t, err)
	request.Header.Set("X-CSRF-Token", first.CSRFToken)
	done := make(chan struct{})
	var authenticationResponse *http.Response // owned body, read only after completion
	var authenticationErr error               // read only after the done channel publishes completion
	// Publish the real HTTP result only after its request returns. Cancellation
	// releases the authority barrier before joining this goroutine on every exit.
	go func() {
		defer close(done)
		authenticationResponse, authenticationErr = replicaClient.Do(request)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
			if authenticationResponse != nil {
				require.NoError(t, authenticationResponse.Body.Close())
			}
		case <-time.After(5 * time.Second):
			t.Error("in-flight authentication did not stop before fixture cleanup")
		}
	}()
	select {
	case status := <-barrier.observed:
		require.Equal(t, initial.Account, status.Account)
		require.Equal(t, identity.CentralEligibilityActive, status.Eligibility)
	case <-done:
		t.Fatal("HTTP authentication completed before the logout barrier")
	case <-ctx.Done():
		t.Fatal("real authority response did not reach the logout barrier")
	}
	// The proxy reports its positive upstream and database witness separately
	// from downstream failure, so an unrelated transport error cannot pass here.
	// Its short-lived transport owns forwarding connections and has no cookie jar
	// that could append another credential to the original request's headers.
	forwardTransport := &http.Transport{DisableKeepAlives: true}
	defer forwardTransport.CloseIdleConnections()
	forwardClient := &http.Client{Transport: forwardTransport, Timeout: 5 * time.Second, CheckRedirect: client.CheckRedirect}
	committed := make(chan error, 1)
	proxy := http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		witnessErr := centralNativeObserveLogout(incoming, forwardClient, origin, replica.Flow.Store, initial.Digest)
		committed <- witnessErr
		if witnessErr != nil {
			writer.WriteHeader(http.StatusBadGateway)
			return
		}
		// No downstream headers or body have been written. The standard server
		// abort closes this HTTP connection while retaining ownership of its cleanup.
		panic(http.ErrAbortHandler)
	})
	proxyClient, stopProxy := centralNativeLoopbackClient(t, ctx, client, origin, proxy)
	defer stopProxy()
	logout, err := http.NewRequestWithContext(ctx, http.MethodPost, origin.String()+"/api/v1/auth/central/logout", strings.NewReader("{}"))
	require.NoError(t, err)
	logout.Header.Set("Content-Type", "application/json")
	logout.Header.Set("Origin", origin.String())
	logout.Header.Set("X-CSRF-Token", first.CSRFToken)
	lostResponse, lostErr := proxyClient.Do(logout)
	if lostResponse != nil {
		require.NoError(t, lostResponse.Body.Close())
	}
	select {
	case witnessErr := <-committed:
		require.NoError(t, witnessErr)
	case <-ctx.Done():
		t.Fatal("logout proxy did not observe a committed successful response")
	}
	require.Error(t, lostErr, "successful logout must lose its actual downstream response")
	require.Nil(t, lostResponse, "no successful response headers may reach the caller")
	require.False(t, errors.Is(lostErr, context.DeadlineExceeded), "a client timeout cannot supply the transport-loss witness")
	require.NoError(t, ctx.Err(), "the transport loss must precede the scenario deadline")
	var retained string
	for _, cookie := range client.Jar.Cookies(origin) {
		if cookie.Name == "gettok-central-test" {
			retained = cookie.Value
		}
	}
	require.True(t, secret == retained, "transport loss must leave the original browser cookie intact")
	persisted, err := replica.Flow.Store.ReadSession(ctx, initial.Digest)
	require.NoError(t, err)
	require.NotNil(t, persisted.RevokedAt)
	initial.RevokedAt = persisted.RevokedAt
	require.Equal(t, initial, persisted, "logout must preserve the original proof, counters and deadline")
	// Releasing the unmodified ACTIVE response now exercises publication after
	// durable local revocation, while the caller still holds its original cookie.
	close(barrier.release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("authentication did not finish after durable logout")
	}
	require.True(t, authenticationErr == nil, "the second BFF must return an actual HTTP refusal")
	require.NotNil(t, authenticationResponse)
	require.Equal(t, http.StatusUnauthorized, authenticationResponse.StatusCode)
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(initial.ExpiresAt), "expiry must not supply the logout refusal")
}

// centralNativeLoopbackClient owns a temporary HTTP listener and routes one
// client's requests there while preserving the configured public URL and Host.
// Its cookie jar is the caller's original jar, so admission still receives the
// actual browser credential. Only the TCP destination changes, as it would at
// an ingress selecting a replica.
//
// The returned stop function cancels handlers, closes owned connections and
// waits for the listener before database teardown;
// shutdown timeout or forced close fails the test.
func centralNativeLoopbackClient(t *testing.T, parent context.Context, browser *http.Client, origin *url.URL, handler http.Handler) (*http.Client, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	listener, err := net.Listen("tcp", net.JoinHostPort(origin.Hostname(), "0"))
	if err != nil {
		cancel()
		t.Fatal("native loopback listener could not start")
	}
	// Match the original native BFF's finite header, body and response limits;
	// the shared scenario context separately bounds handler and authority work.
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	served := make(chan error, 1)
	// Refuse stalled TCP setup within this fixture's five-second connection budget.
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(requestContext context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != origin.Host {
			return nil, errors.New("native routing refused a different public origin")
		}
		return dialer.DialContext(requestContext, network, listener.Addr().String())
	}}
	// The buffered completion belongs to this listener alone. Stop cancels its
	// request contexts before awaiting graceful shutdown and the serving result.
	go func() { served <- server.Serve(listener) }()
	stop := func() {
		cancel()
		transport.CloseIdleConnections()
		shutdownContext, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			// Force cleanup after the bounded graceful wait, but retain failure so
			// an abandoned handler cannot be hidden by closing its listening socket.
			t.Error("native HTTP listener did not shut down gracefully")
			if err := server.Close(); err != nil {
				t.Error("native HTTP listener forced close failed")
			}
		}
		select {
		case err := <-served:
			require.ErrorIs(t, err, http.ErrServerClosed)
		case <-time.After(5 * time.Second):
			t.Error("native HTTP serving goroutine did not stop")
		}
	}
	return &http.Client{Jar: browser.Jar, Transport: transport, Timeout: browser.Timeout, CheckRedirect: browser.CheckRedirect}, stop
}

// centralNativeObserveLogout forwards the fixture's exact logout to the first
// BFF and observes its committed success before permitting downstream loss.
// The original Host, cookies, Origin and CSRF proof remain unchanged. Success
// requires the real response envelope and a read of that same session's revoked
// database row; malformed input or any upstream, parsing or database error
// returns failure without authorizing the deliberate connection abort. This
// helper never writes a downstream response or performs revocation itself.
func centralNativeObserveLogout(request *http.Request, client *http.Client, origin *url.URL, store identity.CentralSessionStore, digest string) error {
	if request.Method != http.MethodPost || request.URL.Path != "/api/v1/auth/central/logout" || request.URL.RawQuery != "" || request.Host != origin.Host {
		return errors.New("native logout proxy received an unexpected request")
	}
	// Permit the fixture's two-byte body only, reading one extra byte to reject
	// additional input before forwarding any request to the production handler.
	body, err := io.ReadAll(io.LimitReader(request.Body, 3))
	if err != nil || string(body) != "{}" {
		return errors.New("native logout proxy received an unexpected body")
	}
	forward := request.Clone(request.Context())
	forward.URL.Scheme, forward.URL.Host = origin.Scheme, origin.Host
	forward.RequestURI = ""
	forward.Body = io.NopCloser(bytes.NewReader(body))
	response, err := client.Do(forward)
	if err != nil {
		return errors.New("native logout upstream transport failed")
	}
	// The required success evidence is the result code and revoked flag. Bound
	// retained bytes and close the upstream body before inspecting durable state.
	data, readErr := io.ReadAll(io.LimitReader(response.Body, 1025))
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil || len(data) > 1024 || response.StatusCode != http.StatusOK || len(response.Header.Values("Set-Cookie")) != 0 {
		return errors.New("native logout upstream success was not observed")
	}
	var envelope struct {
		Code *int `json:"code"` // present application result code
		Data struct {
			Revoked bool `json:"revoked"` // committed local revocation result
		} `json:"data"` // actual BFF success projection
	}
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Code == nil || *envelope.Code != 0 || !envelope.Data.Revoked {
		return errors.New("native logout success envelope was not observed")
	}
	persisted, err := store.ReadSession(request.Context(), digest)
	if err != nil || persisted.Digest != digest || persisted.RevokedAt == nil {
		return errors.New("native logout durable revocation was not observed")
	}
	return nil
}

// centralNativeClosure closes a freshly authenticated fixture account through
// the production Identity lifecycle and consumes its terminal obligation through
// the real provider adapter and existing application store. The new cookie must
// work before closure and fail while its original deadline is still live, so
// earlier suspension and ordinary expiry cannot supply the closure witness.
//
// The first terminal report loses its response only after a real public repair
// read and local database reads confirm commitment. A fresh terminal client and
// consumer recover in this process, preserving the original fence and session
// timestamps. Exact replay and a delayed login then reuse the captured evidence
// without extending its deadline or changing ownership and funds.
func centralNativeClosure(t *testing.T, db *sql.DB, flow *identity.CentralFlow, configuration authconfig.CentralIdentityConfig, previous centralNativeSession) {
	t.Helper()
	origin, err := url.Parse(configuration.Origin)
	require.NoError(t, err)
	fresh := centralNativeReauthenticate(t, db, flow, origin, previous)
	closureStore, ok := flow.Store.(identity.CentralClosureStore)
	require.True(t, ok, "production central storage must expose its terminal fence capability")
	options := provider.CentralAuthorityOptions{
		BaseURL: configuration.APIURL, TokenURL: flow.Options.OIDC.TokenURL,
		WorkloadClientID: configuration.TerminalClientID, WorkloadClientSecret: configuration.TerminalClientSecret,
	}
	authority := provider.NewCentralClosureClient(options)
	// Release this independent client's idle connections before the surrounding
	// service and database cleanup. The fixture owns every terminal request here.
	t.Cleanup(authority.CloseIdleConnections)
	priorRepairs, err := authority.ListRepairRequiredClosures(t.Context(), "")
	require.NoError(t, err)
	response, _ := centralNativeRequest(t, fresh.client, http.MethodGet, origin.String()+"/api/v1/auth/me", "", "", fresh.bootstrap.CSRFToken)
	require.Equal(t, http.StatusOK, response.StatusCode, "fresh post-cutoff cookie must work before closure")
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(fresh.bootstrap.ExpiresAt))
	account := fresh.completion.Status.Account
	centralNativeCommand(t, "GETTOK_NATIVE_LIFECYCLE_COMMAND", account.AccountID, account.AuthorityIncarnation, "close", strconv.FormatUint(fresh.completion.Status.Revision, 10))
	pending, err := authority.ListPendingClosures(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, pending.Participants, 1)
	require.Empty(t, pending.NextAfterAccountID)
	reference := pending.Participants[0]
	require.Equal(t, account, reference.Account)
	require.Equal(t, fresh.completion.Status.Revision+1, reference.ClosureRevision)
	require.Equal(t, fresh.completion.Session.AttachmentGeneration, reference.ParticipantGeneration)
	require.Equal(t, identity.CentralClosureManifestVersion, reference.ManifestVersion)
	loss := centralNativeLoseClosureReport(t, db, closureStore, options, flow.Options.Policy.AuthorityIncarnation, reference, fresh.completion.Session, authority)
	// The failed consumer and its proxy have already stopped. Replace the direct
	// observer too, so recovery constructs a new credential cache and consumer
	// against committed storage rather than retaining the first caller's result.
	authority.CloseIdleConnections()
	authority = provider.NewCentralClosureClient(options)
	t.Cleanup(authority.CloseIdleConnections)
	consumer, err := identity.NewCentralClosureConsumer(authority, closureStore, flow.Options.Policy.AuthorityIncarnation)
	require.NoError(t, err)
	batch, err := consumer.ConsumePending(t.Context(), "")
	require.NoError(t, err)
	require.Zero(t, batch.Processed, "the committed report must no longer appear as pending after composition restart")
	require.Empty(t, batch.NextAfterAccountID)
	var recordedAt time.Time
	var revision, generation uint64
	var version uint32
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT closure_revision,participant_generation,manifest_version,recorded_at
 FROM central_identity_closures WHERE authority_incarnation=$1 AND account_id=$2`, account.AuthorityIncarnation, account.AccountID).Scan(&revision, &generation, &version, &recordedAt))
	require.Equal(t, reference.ClosureRevision, revision)
	require.Equal(t, reference.ParticipantGeneration, generation)
	require.Equal(t, reference.ManifestVersion, version)
	require.True(t, loss.recordedAt.Equal(recordedAt), "recovery must retain the fence observed before response loss")
	var unrevoked int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM central_identity_sessions WHERE local_user_id=$1 AND revoked_at IS NULL", previous.User.ID).Scan(&unrevoked))
	require.Zero(t, unrevoked)
	revoked, err := flow.Store.ReadSession(t.Context(), fresh.completion.Session.Digest)
	require.NoError(t, err)
	require.NotNil(t, revoked.RevokedAt)
	require.True(t, loss.revokedAt.Equal(*revoked.RevokedAt), "recovery must retain the original local withdrawal timestamp")
	expected := fresh.completion.Session
	expected.RevokedAt = revoked.RevokedAt
	require.Equal(t, expected, revoked, "closure must preserve the original owner, proof, counters and deadline")
	// Bound both sides of this response by the original human deadline. The
	// request uses the same cookie that succeeded immediately before terminal delivery.
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(fresh.bootstrap.ExpiresAt))
	response, _ = centralNativeRequest(t, fresh.client, http.MethodGet, origin.String()+"/api/v1/auth/me", "", "", fresh.bootstrap.CSRFToken)
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(fresh.bootstrap.ExpiresAt))
	require.Equal(t, http.StatusUnauthorized, response.StatusCode, "terminal closure must reject the still-live replacement cookie")
	repairs, err := authority.ListRepairRequiredClosures(t.Context(), "")
	require.NoError(t, err)
	require.Contains(t, repairs.Participants, reference)
	require.Len(t, repairs.Participants, len(priorRepairs.Participants)+1)
	for _, prior := range priorRepairs.Participants {
		require.Contains(t, repairs.Participants, prior)
	}
	// Replay both production operations with the exact participant. Their original
	// durable timestamps must survive even when the caller repeats a completed report.
	require.NoError(t, closureStore.RecordClosure(t.Context(), reference))
	require.NoError(t, authority.ReportRepairRequired(t.Context(), reference))
	var replayedAt time.Time
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT recorded_at FROM central_identity_closures WHERE authority_incarnation=$1 AND account_id=$2", account.AuthorityIncarnation, account.AccountID).Scan(&replayedAt))
	require.True(t, recordedAt.Equal(replayedAt))
	replayed, err := flow.Store.ReadSession(t.Context(), fresh.completion.Session.Digest)
	require.NoError(t, err)
	require.Equal(t, revoked.RevokedAt, replayed.RevokedAt)
	batch, err = consumer.ConsumePending(t.Context(), "")
	require.NoError(t, err)
	require.Zero(t, batch.Processed)
	require.Empty(t, batch.NextAfterAccountID)
	// Only the local opaque identifier changes for this delayed commit. Keeping
	// the captured real proof, status and deadlines isolates refusal by the fence.
	late := fresh.completion
	secret, err := identity.RandomHexString(32)
	require.NoError(t, err)
	late.Session.Digest = identity.CentralSecretDigest(secret)
	require.NoError(t, identity.AuthorizeCentralSession(late.Policy, late.Session, late.Status, late.RequestStartedAt, time.Now().UTC(), identity.CentralAccessOrdinary), "captured pre-close admission must remain independently live")
	_, err = flow.Store.CompleteLogin(t.Context(), late)
	require.ErrorIs(t, err, identity.ErrCentralAccountInactive)
	var count int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM central_identity_sessions WHERE token_hash=$1", late.Session.Digest).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM users").Scan(&count))
	require.Equal(t, 1, count)
	var balance float64
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT balance FROM users WHERE id=$1 AND central_managed", previous.User.ID).Scan(&balance))
	require.Equal(t, previous.User.Balance, balance)
	t.Log(`{"nativeGetTokClosure":"passed"}`)
}

// centralNativeLoseClosureReport consumes the real pending obligation through
// a temporary terminal proxy and loses one successful report before response
// headers reach the production client. Its positive witness requires HTTP 200,
// a separate production repair-page read and the local fence and withdrawal
// rows. The response body stays opaque; the public repair decoder supplies the
// committed outcome instead of a fixture implementation of the wire protocol.
//
// The failed call must finish within the existing five-second RPC budget, so
// timeout cannot substitute for the deliberate loss. This function stops the
// first adapter, owned listener and forwarding transport before returning the
// original persistence timestamps to the caller's new in-process composition.
func centralNativeLoseClosureReport(t *testing.T, db *sql.DB, store identity.CentralClosureStore, options provider.CentralAuthorityOptions, incarnation string, reference identity.CentralClosureReference, issued identity.CentralSession, observer *provider.CentralClosureClient) centralNativeClosureWitness {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	origin, err := url.Parse(options.BaseURL)
	require.NoError(t, err)
	require.Equal(t, "http", origin.Scheme, "native terminal authority must use its disposable loopback endpoint")
	require.True(t, net.ParseIP(origin.Hostname()).IsLoopback())
	listener, err := net.Listen("tcp", net.JoinHostPort(origin.Hostname(), "0"))
	require.NoError(t, err)
	forwardTransport := &http.Transport{DisableKeepAlives: true}
	forwardClient := &http.Client{Transport: forwardTransport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	committed := make(chan centralNativeClosureWitness, 1)
	var reports atomic.Int32 // counts actual report requests without sharing an unsynchronized handler variable
	prefix := strings.TrimSuffix(origin.Path, "/") + "/identity.v1.IdentityClosureService/"
	proxy := http.HandlerFunc(func(writer http.ResponseWriter, incoming *http.Request) {
		report := incoming.URL.Path == prefix+"ReportClosure"
		if incoming.Method != http.MethodPost || incoming.URL.RawQuery != "" || incoming.URL.RawPath != "" || (!report && incoming.URL.Path != prefix+"ListPendingClosures") {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if report && reports.Add(1) != 1 {
			writer.WriteHeader(http.StatusBadGateway)
			return
		}
		response, data, forwardErr := centralNativeForwardClosure(incoming, forwardClient, origin)
		if !report {
			if forwardErr != nil {
				writer.WriteHeader(http.StatusBadGateway)
				return
			}
			for key, values := range response.Header {
				writer.Header()[key] = append([]string(nil), values...)
			}
			writer.WriteHeader(response.StatusCode)
			if _, err := writer.Write(data); err != nil {
				return
			}
			return
		}
		witness := centralNativeClosureWitness{err: forwardErr}
		if witness.err == nil && response.StatusCode != http.StatusOK {
			witness.err = errors.New("native terminal upstream HTTP success was not observed")
		}
		if witness.err == nil {
			witness = centralNativeReadClosureOutcome(incoming.Context(), db, observer, reference, issued)
		}
		// A separate positive result must precede the connection abort. Any upstream
		// or readback failure returns an ordinary error response and fails the witness.
		committed <- witness
		if witness.err != nil {
			writer.WriteHeader(http.StatusBadGateway)
			return
		}
		panic(http.ErrAbortHandler)
	})
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	served := make(chan error, 1)
	options.BaseURL = "http://" + listener.Addr().String() + origin.Path
	first := provider.NewCentralClosureClient(options)
	// Cancel the owned handlers before waiting for graceful shutdown. Forced
	// closure remains a failure, and the serving goroutine is joined before return.
	go func() { served <- server.Serve(listener) }()
	defer func() {
		cancel()
		first.CloseIdleConnections()
		forwardTransport.CloseIdleConnections()
		shutdownContext, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			t.Error("native terminal proxy did not shut down gracefully")
			if err := server.Close(); err != nil {
				t.Error("native terminal proxy forced close failed")
			}
		}
		select {
		case err := <-served:
			require.ErrorIs(t, err, http.ErrServerClosed)
		case <-time.After(5 * time.Second):
			t.Error("native terminal proxy serving goroutine did not stop")
		}
	}()
	consumer, err := identity.NewCentralClosureConsumer(first, store, incarnation)
	require.NoError(t, err)
	started := time.Now()
	batch, consumeErr := consumer.ConsumePending(ctx, "")
	elapsed := time.Since(started)
	var witness centralNativeClosureWitness // read only after the proxy publishes its completed observations
	select {
	case witness = <-committed:
		require.NoError(t, witness.err)
	case <-ctx.Done():
		t.Fatal("native terminal proxy did not observe committed report state")
	}
	require.ErrorIs(t, consumeErr, identity.ErrCentralUnavailable)
	require.Equal(t, identity.CentralClosureBatch{}, batch, "a lost report must not count as processed or advance a cursor")
	require.EqualValues(t, 1, reports.Load())
	require.NoError(t, ctx.Err())
	require.Less(t, elapsed, 5*time.Second, "the entire consume call must finish before its later-starting RPC deadline")
	return witness
}

// centralNativeForwardClosure forwards bounded opaque Connect messages to the
// real authority without choosing credentials, changing the request body or
// interpreting a receipt. It preserves the original method and protocol headers
// while selecting only the fixture's known upstream origin. Both bodies are
// bounded by the production client's read limit, and the upstream response is
// closed before any durable readback or deliberate downstream loss can begin.
func centralNativeForwardClosure(request *http.Request, client *http.Client, origin *url.URL) (*http.Response, []byte, error) {
	// One extra byte distinguishes the maximum accepted message from truncation;
	// reading stops before an oversized body can be forwarded or retained.
	body, err := io.ReadAll(io.LimitReader(request.Body, 65537))
	if err != nil || len(body) > 65536 {
		return nil, nil, errors.New("native terminal request body was not bounded")
	}
	forward := request.Clone(request.Context())
	forward.URL.Scheme, forward.URL.Host, forward.Host = origin.Scheme, origin.Host, origin.Host
	forward.RequestURI = ""
	forward.Body = io.NopCloser(bytes.NewReader(body))
	response, err := client.Do(forward)
	if err != nil {
		return nil, nil, errors.New("native terminal upstream transport failed")
	}
	data, readErr := io.ReadAll(io.LimitReader(response.Body, 65537))
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil || len(data) > 65536 {
		return nil, nil, errors.New("native terminal response body was not bounded")
	}
	return response, data, nil
}

// centralNativeReadClosureOutcome observes the committed report through a
// separate production terminal client and then reads the same account's local
// fence and session withdrawal. The exact captured participant must appear in
// the real repair page before downstream loss is permitted. PostgreSQL reads
// retain both original timestamps for later recovery assertions; this function
// performs no fencing, session mutation or outcome report of its own, and any
// missing or contradictory observation prevents the intentional connection abort.
func centralNativeReadClosureOutcome(ctx context.Context, db *sql.DB, observer *provider.CentralClosureClient, reference identity.CentralClosureReference, issued identity.CentralSession) centralNativeClosureWitness {
	repairs, err := observer.ListRepairRequiredClosures(ctx, "")
	if err != nil {
		return centralNativeClosureWitness{err: errors.New("native terminal public repair readback failed")}
	}
	found := false
	for _, participant := range repairs.Participants {
		found = found || participant == reference
	}
	if !found {
		return centralNativeClosureWitness{err: errors.New("native terminal committed outcome was not observed")}
	}
	var witness centralNativeClosureWitness
	var revision, generation uint64
	var version uint32
	err = db.QueryRowContext(ctx, `SELECT closure_revision,participant_generation,manifest_version,recorded_at
 FROM central_identity_closures WHERE authority_incarnation=$1 AND account_id=$2`, reference.Account.AuthorityIncarnation, reference.Account.AccountID).Scan(&revision, &generation, &version, &witness.recordedAt)
	if err != nil || revision != reference.ClosureRevision || generation != reference.ParticipantGeneration || version != reference.ManifestVersion || witness.recordedAt.IsZero() {
		return centralNativeClosureWitness{err: errors.New("native terminal exact local fence was not observed")}
	}
	err = db.QueryRowContext(ctx, "SELECT revoked_at FROM central_identity_sessions WHERE token_hash=$1 AND local_user_id=$2", issued.Digest, issued.LocalUserID).Scan(&witness.revokedAt)
	if err != nil || witness.revokedAt.IsZero() {
		return centralNativeClosureWitness{err: errors.New("native terminal local withdrawal was not observed")}
	}
	return witness
}

// centralNativeReauthenticate enables the suspended fixture account and obtains
// another BFF session through a new real Keycloak password ceremony. The empty
// cookie jar cannot reuse the earlier provider browser session. Authentication
// starts after the observed cutoff, its declared clock margin and one second of
// issuer timestamp precision; this bounded wait follows recorded evidence.
//
// The returned completion retains the actual persisted authority and session
// facts from that login. Later closure assertions may change its local digest
// but never its proof, counters, observation time or authentication deadline.
func centralNativeReauthenticate(t *testing.T, db *sql.DB, flow *identity.CentralFlow, origin *url.URL, previous centralNativeSession) centralNativeClosureLogin {
	t.Helper()
	var data []byte
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT status_evidence FROM central_identity_bindings WHERE local_user_id=$1", previous.User.ID).Scan(&data))
	var suspended identity.CentralStatusEvidence
	require.NoError(t, json.Unmarshal(data, &suspended))
	require.Equal(t, identity.CentralEligibilitySuspended, suspended.Eligibility)
	require.False(t, suspended.AuthenticationCutoff.IsZero())
	centralNativeCommand(t, "GETTOK_NATIVE_LIFECYCLE_COMMAND", suspended.Account.AccountID, suspended.Account.AuthorityIncarnation, "enable", strconv.FormatUint(suspended.Revision, 10))
	// Keycloak auth_time has whole-second precision. Wait for the actual cutoff
	// margin before requesting credentials, so rounding cannot reuse pre-cutoff proof.
	delay := time.Until(suspended.AuthenticationCutoff.Add(identity.CentralClockUncertainty + time.Second))
	require.LessOrEqual(t, delay, identity.CentralClockUncertainty+time.Second, "fixture cutoff must not demand an unbounded future wait")
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-t.Context().Done():
			t.Fatal("native reauthentication was cancelled before its observed cutoff")
		}
	}
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	httpClient := &http.Client{Jar: jar, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	issuer, err := url.Parse(flow.Options.OIDC.IssuerURL)
	require.NoError(t, err)
	centralNativeLogin(t, httpClient, origin, issuer, identity.CentralIntentLogin, "")
	started := time.Now().UTC()
	response, body := centralNativeRequest(t, httpClient, http.MethodGet, origin.String()+"/api/v1/auth/central/session", "", "", "")
	require.Equal(t, http.StatusOK, response.StatusCode)
	var fresh centralNativeSession
	centralNativeDecode(t, body, &fresh)
	require.Equal(t, previous.User.ID, fresh.User.ID)
	require.Equal(t, previous.User.Balance, fresh.User.Balance)
	require.NotEqual(t, previous.CSRFToken, fresh.CSRFToken)
	completion := identity.CentralLoginCompletion{Intent: identity.CentralLoginIntent{Intent: identity.CentralIntentLogin}, Policy: flow.Options.Policy, RequestStartedAt: started}
	var statusJSON, sessionJSON []byte
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT binding.issuer,binding.subject,binding.status_evidence,issued.session_evidence
 FROM central_identity_bindings AS binding JOIN central_identity_sessions AS issued USING(local_user_id)
 WHERE binding.local_user_id=$1 AND issued.session_evidence->>'CSRFSecret'=$2 AND issued.revoked_at IS NULL`, fresh.User.ID, fresh.CSRFToken).Scan(&completion.Issuer, &completion.Subject, &statusJSON, &sessionJSON))
	require.NoError(t, json.Unmarshal(statusJSON, &completion.Status))
	require.NoError(t, json.Unmarshal(sessionJSON, &completion.Session))
	require.Equal(t, identity.CentralEligibilityActive, completion.Status.Eligibility)
	require.Equal(t, suspended.Revision+1, completion.Status.Revision)
	require.Equal(t, suspended.SecurityEpoch, completion.Status.SecurityEpoch)
	require.True(t, completion.Session.Admission.AuthenticatedAt.After(suspended.AuthenticationCutoff.Add(identity.CentralClockUncertainty)), "fresh provider authentication must cross the real suspension cutoff")
	require.NoError(t, identity.AuthorizeCentralSession(completion.Policy, completion.Session, completion.Status, started, time.Now().UTC(), identity.CentralAccessOrdinary))
	t.Log(`{"nativeGetTokStage":"fresh-post-cutoff-login"}`)
	return centralNativeClosureLogin{client: httpClient, bootstrap: fresh, completion: completion}
}

// centralNativeLogin follows the configured native issuer and exact BFF
// callback using the real cookie jar. The first flow can submit the synthetic
// Keycloak credentials, while later flows reuse its provider session. Every
// response is handled explicitly within a finite redirect budget, so an
// unexpected destination cannot receive those credentials. The final frontend
// callback must have the exact configured origin and path, no credentials or
// fragment, and either no query or one expected public error. Successful flows
// also require the real HttpOnly cookie without logging provider URLs or payloads.
func centralNativeLogin(t *testing.T, client *http.Client, origin, issuer *url.URL, intent, expectedError string) {
	t.Helper()
	centralNativeLoginContext(t, t.Context(), client, origin, issuer, intent, expectedError)
}

// centralNativeLoginContext follows the same real provider redirect sequence
// within the caller's existing deadline. The ordinary wrapper supplies the test
// context; the native-session-loss case supplies its shorter case context, so
// cancellation reaches every credential form and callback request before another
// redirect can proceed. It preserves the exact origin, callback, cookie and
// public-error assertions and does not renew any provider token or local session.
func centralNativeLoginContext(t *testing.T, ctx context.Context, client *http.Client, origin, issuer *url.URL, intent, expectedError string) {
	t.Helper()
	response, body := centralNativeRequestContext(t, ctx, client, http.MethodPost, origin.String()+"/api/v1/auth/central/start", `{"intent":"`+intent+`"}`, origin.String(), "")
	require.Equal(t, http.StatusOK, response.StatusCode)
	var start struct {
		AuthorizationURL string `json:"authorization_url"` // trusted server-created provider destination
	}
	centralNativeDecode(t, body, &start)
	next, err := url.Parse(start.AuthorizationURL)
	require.True(t, err == nil, "native provider destination must be a valid URL; diagnostic URL is withheld")
	require.Equal(t, issuer.Scheme+"://"+issuer.Host, next.Scheme+"://"+next.Host)
	response, body = centralNativeRequestContext(t, ctx, client, http.MethodGet, next.String(), "", "", "")
	for range 8 {
		if response.StatusCode == http.StatusOK {
			form := regexp.MustCompile(`<form\b[^>]*\baction="([^"]+)"`).FindSubmatch(body)
			require.Len(t, form, 2, "native Keycloak credential form must be present")
			action, err := url.Parse(html.UnescapeString(string(form[1])))
			require.True(t, err == nil, "native credential form must have a valid action; diagnostic URL is withheld")
			require.Equal(t, issuer.Scheme+"://"+issuer.Host, action.Scheme+"://"+action.Host)
			payload := url.Values{"username": {"fixture-gettok"}, "password": {centralNativeRequired(t, "IDENTITY_TEST_USER_PASSWORD")}}.Encode()
			response, body = centralNativeRequestContext(t, ctx, client, http.MethodPost, action.String(), payload, issuer.Scheme+"://"+issuer.Host, "")
			continue
		}
		require.Contains(t, []int{http.StatusFound, http.StatusSeeOther}, response.StatusCode, "native provider must return a bounded redirect")
		destination, err := response.Location()
		require.True(t, err == nil, "native redirect must have a valid location; diagnostic URL is withheld")
		if destination.Host == origin.Host && destination.Path == "/auth/central/callback" {
			require.True(t, destination.Scheme == origin.Scheme && destination.User == nil && destination.Opaque == "" && destination.RawPath == "" && destination.Fragment == "" && destination.RawFragment == "", "frontend callback must have the exact origin and path without userinfo or a fragment")
			if expectedError == "" {
				require.True(t, destination.RawQuery == "" && !destination.ForceQuery, "successful frontend callback must not receive query data")
			} else {
				query, parseErr := url.ParseQuery(destination.RawQuery)
				errorValues := query["error"]
				require.True(t, parseErr == nil && len(query) == 1 && len(errorValues) == 1 && errorValues[0] == expectedError && !destination.ForceQuery, "failed frontend callback must contain exactly its expected public error")
			}
			if expectedError == "" {
				found := false
				for _, cookie := range response.Cookies() {
					if cookie.Name == "gettok-central-test" {
						found = true
						require.True(t, cookie.HttpOnly)
						require.False(t, cookie.Secure, "HTTP is allowed only by the explicit loopback TEST profile")
						require.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
						require.Empty(t, cookie.Domain)
						require.Equal(t, "/", cookie.Path)
					}
				}
				require.True(t, found, "the real BFF callback must issue an HttpOnly TEST cookie")
			}
			return
		}
		require.True(t, destination.Scheme == issuer.Scheme && destination.Host == issuer.Host || destination.Scheme == origin.Scheme && destination.Host == origin.Host && destination.Path == "/api/v1/auth/central/callback", "native redirect may reach only configured issuer or exact BFF callback")
		response, body = centralNativeRequestContext(t, ctx, client, http.MethodGet, destination.String(), "", "", "")
	}
	t.Fatal("native authorization exceeded its finite redirect budget")
}

// centralNativeRequest performs one bounded real request using a client with
// automatic redirects disabled. It closes the response body and reports fixed
// failure messages so transport errors cannot disclose provider URLs, codes or
// cookies. An optional original cookie requires a client without an automatic jar,
// so expiry assertions exercise server admission with the same retained credential.
func centralNativeRequest(t *testing.T, client *http.Client, method, address, payload, origin, csrf string, retainedCookie ...*http.Cookie) (*http.Response, []byte) {
	t.Helper()
	return centralNativeRequestContext(t, t.Context(), client, method, address, payload, origin, csrf, retainedCookie...)
}

// centralNativeRequestContext gives a caller ownership of the complete HTTP
// request and response body without changing the existing client timeout.
// Cancellation therefore reaches an in-flight provider callback or a retained
// cookie read even when it shares a pooled connection. The ordinary wrapper
// retains the test-wide context. Response closure, bounded body reading and
// sanitized transport failures remain in this one implementation for both
// existing scenarios and the separately bounded native-session-loss case.
func centralNativeRequestContext(t *testing.T, ctx context.Context, client *http.Client, method, address, payload, origin, csrf string, retainedCookie ...*http.Cookie) (*http.Response, []byte) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, method, address, strings.NewReader(payload))
	require.True(t, err == nil, "native HTTP request could not be constructed; diagnostic URL is withheld")
	if payload != "" {
		contentType := "application/json"
		if strings.HasPrefix(payload, "password=") || strings.HasPrefix(payload, "username=") {
			contentType = "application/x-www-form-urlencoded"
		}
		request.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if csrf != "" {
		request.Header.Set("X-CSRF-Token", csrf)
	}
	// Replaying an already issued cookie needs a client without an automatic jar;
	// otherwise browser expiry could remove the input before the BFF sees it.
	require.LessOrEqual(t, len(retainedCookie), 1)
	if len(retainedCookie) == 1 {
		require.Nil(t, client.Jar)
		request.AddCookie(retainedCookie[0])
	}
	response, err := client.Do(request)
	require.True(t, err == nil, "native HTTP transport failed; diagnostic URL is withheld")
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	require.NoError(t, response.Body.Close())
	require.NoError(t, err)
	return response, body
}

// centralNativeDecode validates a successful browser envelope and decodes its
// data into the supplied target. Provider credential fields are rejected
// before parsing the projection, preserving the BFF's browser custody
// boundary.
func centralNativeDecode(t *testing.T, body []byte, target any) {
	t.Helper()
	for _, forbidden := range [][]byte{[]byte(`"access_token"`), []byte(`"refresh_token"`), []byte(`"id_token"`)} {
		require.False(t, bytes.Contains(body, forbidden), "browser JSON must not contain provider credentials")
	}
	var envelope struct {
		Code int             `json:"code"` // public numeric success status
		Data json.RawMessage `json:"data"` // browser-safe response projection
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	require.Zero(t, envelope.Code)
	require.NoError(t, json.Unmarshal(envelope.Data, target))
}

// centralNativeCommand executes an explicit native runner argv without shell
// interpretation and validates its bounded completion report. The surrounding
// process owns the environment and supplies only disposable TEST credentials.
// Cancellation first interrupts the child so the browser runner can close its
// Chromium process; the bounded wait then terminates an unresponsive child.
// Arbitrary stdout and stderr never reach test logs, because either may include
// callback URLs or credentials. Browser failures expose only a fixed phase name.
func centralNativeCommand(t *testing.T, name string, trailing ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	centralNativeCommandContext(t, ctx, name, trailing...)
}

// centralNativeCommandContext keeps the caller's original phase deadline while
// retaining the same bounded child output, interruption and completion checks.
func centralNativeCommandContext(t *testing.T, ctx context.Context, name string, trailing ...string) {
	t.Helper()
	var argv []string
	require.NoError(t, json.Unmarshal([]byte(centralNativeRequired(t, name)), &argv))
	require.NotEmpty(t, argv)
	require.True(t, filepath.IsAbs(argv[0]), "native child executable must have an absolute path")
	command := exec.CommandContext(ctx, argv[0], append(argv[1:], trailing...)...)
	command.Env = os.Environ()
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 5 * time.Second
	var output, diagnostic centralNativeOutput
	command.Stdout, command.Stderr = &output, &diagnostic
	err := command.Run()
	if err != nil {
		if name == "GETTOK_NATIVE_BROWSER_COMMAND" && !diagnostic.exceeded {
			var failure struct {
				Result string `json:"nativeGetTokBrowser"` // fixed failure result discriminator
				Phase  string `json:"phase"`               // runner-owned bounded failure location
			}
			if json.Unmarshal(bytes.TrimSpace(diagnostic.data), &failure) == nil && failure.Result == "failed" {
				// Reconstruct only known phases so a modified child cannot put provider
				// errors, callback queries, or credential text into the test output.
				switch failure.Phase {
				case "launch", "rendered-login", "provider-and-callback", "callback-replay", "identity-network-unavailable", "identity-network-recovery", "protected-profile-and-csrf", "reload-restoration", "confirmed-logout":
					t.Logf(`{"nativeGetTokBrowser":"failed","phase":%q}`, failure.Phase)
				}
			}
		}
		t.Fatalf("native %s failed: %v; child credential-bearing diagnostics are withheld", name, err)
	}
	require.False(t, output.exceeded || diagnostic.exceeded, "native child must emit only a bounded completion report")
	var report map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(output.data), &report))
	if name == "GETTOK_NATIVE_BROWSER_COMMAND" {
		require.Equal(t, "passed", report["nativeGetTokBrowser"])
		for _, property := range []string{"renderedLogin", "callbackWithoutCredentials", "callbackReplayRejected", "identityNetworkUnavailableDenied", "identityNetworkRecoveryPreservesDeadline", "cookieHttpOnly", "memoryOnlySession", "csrfRejected", "reloadPreservesDeadline", "logoutRevoked"} {
			require.Equal(t, true, report[property], "native browser must qualify "+property)
		}
		require.Equal(t, "not-admitted", report["independentContinuity"])
		// Log a reconstructed witness only; arbitrary child stdout is never copied.
		t.Log(`{"nativeGetTokBrowser":"passed"}`)
		return
	}
	require.Equal(t, true, report["committed"])
	require.Equal(t, trailing[2], report["action"])
	t.Log(`{"nativeGetTokLifecycle":"committed"}`)
}

// centralNativeRequired reads one explicit native runner setting and fails
// when it is absent. The diagnostic names the setting only, keeping its value
// outside test logs and preventing silently skipped qualification.
func centralNativeRequired(t *testing.T, name string) string {
	t.Helper()
	value := strings.TrimSpace(os.Getenv(name))
	require.NotEmpty(t, value, "native qualification requires "+name)
	return value
}

// centralNativeLoopbackURL validates an explicit native HTTP authority with an
// IPv4 loopback host and port. User information, query overrides and fragments
// are rejected before the fixture uses that endpoint.
func centralNativeLoopbackURL(t *testing.T, name string) *url.URL {
	t.Helper()
	u, err := url.Parse(centralNativeRequired(t, name))
	require.NoError(t, err)
	require.Equal(t, "http", u.Scheme)
	require.Equal(t, "127.0.0.1", u.Hostname())
	require.NotEmpty(t, u.Port())
	require.Nil(t, u.User)
	require.Empty(t, u.RawQuery)
	require.Empty(t, u.Fragment)
	return u
}

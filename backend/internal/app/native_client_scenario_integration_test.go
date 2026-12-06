//go:build integration && native_subscriptions && embed

package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/apikey"
	keypostgres "github.com/TokenFlux/TokenRouter/internal/apikey/postgres"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	identityhttp "github.com/TokenFlux/TokenRouter/internal/identity/httpapi"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	routingpostgres "github.com/TokenFlux/TokenRouter/internal/routing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// native_client_scenario_integration_test.go drives Desktop's installed public
// TypeScript client through the production native HTTP handlers and real
// PostgreSQL authority. A synthetic local account is approved through the real
// Identity service before a private file passes its one-use code to Node. The
// installed client performs exchange, reads, typed refusals and cancellation;
// no application grant, bearer token, recipient or paid period is seeded.
// This focused wire boundary does not claim browser authentication or a complete
// server-process startup, which the separate joined Desktop journey exercises.
//
// A controlled client transport discards one successful refresh response only
// after the real host commits it. SQL observations then distinguish unknown
// delivery from rollback, replay and duplicate authority. The oversized decimal
// account identifier must survive JavaScript unchanged, absent subscription data
// must remain explicit, and untouched ordinary funds must not become native
// allowance. Browser routes are denied in this fixture; rate limiting alone is
// an inert adapter because no Redis policy is under test at this boundary.

// TestNativeInstalledClientGoBoundary proves actual installed-client HTTP success
// and refusal semantics. A lost committed refresh remains uncertain to its
// caller while the original credential becomes unusable exactly once. The
// explicitly enabled synthetic launcher supplies the validated loopback database.
func TestNativeInstalledClientGoBoundary(t *testing.T) {
	require.Equal(t, "true", os.Getenv("GETTOK_NATIVE_SUBSCRIPTIONS_E2E"), "explicit synthetic qualification enablement is required")
	adminURL, err := url.Parse(os.Getenv("GETTOK_NATIVE_DATABASE_URL"))
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", adminURL.Hostname())
	require.True(t, strings.HasSuffix(adminURL.Path, "_test"))
	// Select the authorized launcher database before opening the shared fixture,
	// so its default Docker branch cannot start a separate database owner.
	t.Setenv("TOKENROUTER_TEST_POSTGRES_DSN", adminURL.String())
	db := postgrescontainer.New(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	const userID int64 = 9007199254740993
	const accountID = "9007199254740993"
	const installation = "native-client-go-installation-000001"
	const epoch = "native-client-go-authority-00000001"
	const verifier = "native-client-go-verifier-00000000000000000000001"
	const callback = "http://127.0.0.1:49152/gettok/callback"
	_, err = db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,status,balance) VALUES($1,'native-client-go@example.invalid','synthetic-password','active',100)`, userID)
	require.NoError(t, err)
	users := identitypostgres.NewUserStore(client, db)
	subscriptions := billingpostgres.NewUserSubscriptionRepository(client)
	keys := apikey.NewAPIKeyService(keypostgres.NewKeyStore(client, db, nil), users, routingpostgres.NewGroupStore(client, db, routingpostgres.GroupStoreOptions{}), subscriptions, nil, nil, nil)
	router := gin.New()
	server := httptest.NewUnstartedServer(router)
	defer server.Close()
	origin := "http://" + server.Listener.Addr().String()
	store, err := identitypostgres.NewNativeClientStore(db, origin, epoch)
	require.NoError(t, err)
	resources := nativeClientResources{db: db, subscriptions: subscriptions, keys: keys, calendar: timezone.NewCalendar(time.UTC), origin: origin}
	service, err := identity.NewNativeClientService(origin, store, users, nativeRecipientKeys{keys: keys}, resources, nil)
	require.NoError(t, err)
	var tokenRequests atomic.Int32
	router.Use(func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && c.Request.URL.Path == "/api/v1/native/token" {
			tokenRequests.Add(1)
		}
		c.Next()
	})
	denyBrowser := func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) }
	identityhttp.RegisterNativeClientRoutes(router.Group("/api/v1"), service, identityhttp.AuthRouteMiddleware{
		JWT: denyBrowser, BackendUser: denyBrowser, Panel: denyBrowser,
		Limit: func(string, int, time.Duration) gin.HandlerFunc { return func(c *gin.Context) { c.Next() } },
	})
	server.Start()
	challenge := sha256.Sum256([]byte(verifier))
	attempt, _, err := service.Begin(ctx, identity.NativeAuthorizeRequest{ClientID: identity.NativeClientID, Resource: origin, InstallationID: installation, State: "native-client-go-state-000000000001", CodeChallenge: base64.RawURLEncoding.EncodeToString(challenge[:]), RedirectURI: callback})
	require.NoError(t, err)
	_, err = service.Review(ctx, attempt.ID, userID, "synthetic-native-browser-session")
	require.NoError(t, err)
	redirect, err := service.Approve(ctx, attempt.ID, userID, "synthetic-native-browser-session", true)
	require.NoError(t, err)
	target, err := url.Parse(redirect)
	require.NoError(t, err)
	code := target.Query().Get("code")
	require.NotEmpty(t, code)
	var count int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gettok_native_grants WHERE user_id=$1`, userID).Scan(&count))
	require.Zero(t, count, "approval alone must not issue application authority")

	// Only the fixed checked-out Desktop entrypoint receives these credentials.
	// Its output is restricted to constant phases, so failed assertions cannot
	// turn a private authority fixture into retained public qualification logs.
	root := nativeJoinedRoot(t)
	desktopDirectory := filepath.Join(root, "desktop-fixture")
	script := filepath.Join(desktopDirectory, "scripts/e2e/gettok-native-client-go.mts")
	require.FileExists(t, script)
	fixture := filepath.Join(t.TempDir(), "native-client-input.json")
	contents, err := json.Marshal(map[string]any{
		"origin": origin, "accountId": accountID, "installationId": installation,
		"exchange": map[string]string{"code": code, "codeVerifier": verifier, "redirectUri": callback},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fixture, contents, 0o600))
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	consumer := startTestProcess(t, node, desktopDirectory, []string{"GETTOK_NATIVE_CLIENT_GO_FIXTURE=" + fixture}, "--", script)
	require.NoError(t, consumer.wait(t, 45*time.Second), consumer.output.text())
	require.Contains(t, consumer.output.text(), `"nativeClientGo":"passed"`)
	require.Equal(t, int32(3), tokenRequests.Load(), "one exchange, one committed refresh and one explicit refused replay; cancellation dispatches nothing")
	var revision int64
	var observedAccount, observedInstallation string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT user_id::text,installation_id,revision FROM gettok_native_grants WHERE user_id=$1 AND revoked_at IS NULL`, userID).Scan(&observedAccount, &observedInstallation, &revision))
	require.Equal(t, accountID, observedAccount)
	require.Equal(t, installation, observedInstallation)
	require.Equal(t, int64(2), revision, "a lost response cannot undo or duplicate the committed rotation")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gettok_native_grants WHERE user_id=$1`, userID).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gettok_native_revocation_proofs WHERE grant_id IN (SELECT id FROM gettok_native_grants WHERE user_id=$1)`, userID).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gettok_native_recipients WHERE user_id=$1`, userID).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1`, userID).Scan(&count))
	require.Zero(t, count)
	var balance float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1`, userID).Scan(&balance))
	require.Equal(t, 100.0, balance)
	t.Log(`{"nativeInstalledClientGoBoundary":"passed","authority":"postgres","transport":"actual-http"}`)
}

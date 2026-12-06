//go:build integration && native_subscriptions && embed

package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/protocol"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
	"github.com/TokenFlux/TokenRouter/internal/web"
)

// native_subscription_scenario_integration_test.go joins the normal application
// graph, its embedded browser, the real payment SDK host and actual Desktop.
// It covers native_client.go, native_client_resources.go, native_payments.go and
// gateway completion through public flows. Synthetic providers produce signed
// payment evidence and bounded model responses; no fixture inserts application
// grants, managed keys, paid cycles or native receipts.
//
// Services run beneath one test process so namespace-isolated executors can
// reach their loopback listeners. PostgreSQL uses the existing migrated fixture,
// Redis runs as an owned child, and production Initialize/Run serves every route.
// Browser purchase precedes Desktop authorization. Children finish before the
// application drains and disposable storage closes. A missing real OS keychain
// fails qualification; the fixture never substitutes an insecure credential store.

// nativeJoinedFixture gives the browser and Desktop synthetic user inputs only.
type nativeJoinedFixture struct {
	Origin         string `json:"origin"`         // canonical application loopback origin
	Email          string `json:"email"`          // synthetic invalid-domain login identity
	Password       string `json:"password"`       // ordinary synthetic password credential
	UserID         string `json:"userId"`         // decimal native account identity
	ModelID        string `json:"modelId"`        // fixed qualified synthetic model
	GroupID        string `json:"groupId"`        // decimal native routing group
	SubscriptionID string `json:"subscriptionId"` // evidence-issued paid grant identity
	CheckoutOrigin string `json:"checkoutOrigin"` // exact synthetic HTTPS origin
	MeteredCost    bool   `json:"meteredCost"`    // actual native settlement witness
}

// nativeJoinedPayment describes one privately started synthetic SDK payment host.
type nativeJoinedPayment struct {
	HostURL           string                     `json:"hostUrl"`           // private payment command origin
	CatalogFile       string                     `json:"catalogFile"`       // immutable local offer catalog
	ServiceSecret     string                     `json:"serviceSecret"`     // private command authentication credential
	CallbackSecret    string                     `json:"callbackSecret"`    // private evidence authentication credential
	Scope             payment.NativePaymentScope `json:"scope"`             // original fixed financial namespace
	ProducerNamespace string                     `json:"producerNamespace"` // SDK delivery producer identity
	CheckoutOrigin    string                     `json:"checkoutOrigin"`    // isolated synthetic HTTPS destination
}

// TestNativeSubscriptionDesktopJourney buys a paid interval through the rendered
// application, then lets actual Desktop authorize and execute its recipients.
// Native SQL observations verify fulfillment, settlement and final withdrawal.
func TestNativeSubscriptionDesktopJourney(t *testing.T) {
	require.Equal(t, "true", os.Getenv("GETTOK_NATIVE_SUBSCRIPTIONS_E2E"), "explicit synthetic qualification enablement is required")
	require.True(t, web.HasEmbeddedFrontend(), "build the real frontend before qualification")
	adminURL, err := url.Parse(os.Getenv("GETTOK_NATIVE_DATABASE_URL"))
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", adminURL.Hostname())
	require.True(t, strings.HasSuffix(adminURL.Path, "_test"))
	paymentURL, err := url.Parse(os.Getenv("GETTOK_PAYMENTS_TEST_DATABASE_URL"))
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", paymentURL.Hostname())
	require.True(t, strings.HasSuffix(paymentURL.Path, "_test"))
	require.NotEqual(t, adminURL.Path, paymentURL.Path, "financial owners use separate fixture databases")
	t.Setenv("TOKENROUTER_TEST_POSTGRES_DSN", adminURL.String())
	db := postgrescontainer.New(t)
	directory := t.TempDir()
	root, err := filepath.Abs("../../..")
	require.NoError(t, err)
	port := freeServerPort(t)
	fixture, plan := nativeJoinedSeed(t, db)
	fixture.Origin = fmt.Sprintf("http://127.0.0.1:%d", port)
	readyFile := filepath.Join(directory, "payment-ready.json")
	command := nativeJoinedCommand(t, "GETTOK_NATIVE_E2E_PAYMENT_COMMAND")
	host := startTestProcess(t, command[0], directory, []string{
		"GETTOK_NATIVE_PAYMENT_SYNTHETIC=true",
		"GETTOK_PAYMENTS_TEST_DATABASE_URL=" + paymentURL.String(),
		"GETTOK_NATIVE_E2E_CALLBACK_ORIGIN=" + fixture.Origin,
		"GETTOK_NATIVE_E2E_GROUP_ID=" + fixture.GroupID,
		"GETTOK_NATIVE_E2E_PLAN_ID=" + plan,
		"GETTOK_NATIVE_E2E_PAYMENT_READY_FILE=" + readyFile,
	}, command[1:]...)
	var paymentHost nativeJoinedPayment
	require.Eventually(t, func() bool {
		select {
		case <-host.done:
			t.Fatal("synthetic payment host stopped before readiness")
		default:
		}
		data, readErr := os.ReadFile(readyFile)
		return readErr == nil && json.Unmarshal(data, &paymentHost) == nil && paymentHost.HostURL != ""
	}, 90*time.Second, 100*time.Millisecond)
	fixture.CheckoutOrigin = paymentHost.CheckoutOrigin
	cfg := nativeJoinedConfig(t, db, adminURL, directory, port, paymentHost)
	run, cancel := context.WithCancel(t.Context())
	restarter := lifecycle.NewRestarter(runtime.GOOS, cancel)
	t.Cleanup(restarter.Close)
	application, err := Initialize(run, cfg, BuildInfo{Version: "native-subscriptions-synthetic"}, restarter)
	require.NoError(t, err)
	finished := make(chan error, 1)
	go func() { finished <- application.Run(run) }()
	// Drain HTTP and financial workers before the fixture closes its storage.
	// Cancellation also reaches this cleanup when a browser or Desktop child fails.
	t.Cleanup(func() {
		cancel()
		select {
		case runErr := <-finished:
			if runErr != nil && !errors.Is(runErr, context.Canceled) {
				t.Errorf("native shutdown failed: %v", runErr)
			}
		case <-time.After(40 * time.Second):
			t.Error("native application shutdown did not finish")
		}
	})
	// Stop SDK ingress and join its work while native receipt HTTP still runs.
	// The existing child owner retains forced reaping for unsuccessful drains.
	t.Cleanup(func() { nativeJoinedStopPaymentHost(t, host) })
	nativeJoinedReady(t, fixture.Origin)
	fixtureFile := filepath.Join(directory, "browser-input.json")
	nativeJoinedWrite(t, fixtureFile, fixture)
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	browser := startTestProcess(t, node, directory, []string{"GETTOK_NATIVE_E2E_FIXTURE=" + fixtureFile, "GETTOK_NATIVE_E2E_BROWSER=" + os.Getenv("GETTOK_NATIVE_E2E_BROWSER")}, filepath.Join(root, "frontend/scripts/test-native-purchase.mjs"))
	require.NoError(t, browser.wait(t, 2*time.Minute), browser.output.text())
	require.Contains(t, browser.output.text(), `"nativePurchaseBrowser":"passed"`)
	require.NoError(t, db.QueryRow(`SELECT cycle.grant_id::text FROM gettok_native_paid_cycles cycle JOIN gettok_native_purchases purchase ON purchase.id=cycle.purchase_id WHERE purchase.user_id=$1 AND purchase.state='active'`, fixture.UserID).Scan(&fixture.SubscriptionID))
	fixtureFile = filepath.Join(directory, "desktop-input.json")
	nativeJoinedWrite(t, fixtureFile, fixture)
	desktopCommand := nativeJoinedCommand(t, "GETTOK_NATIVE_E2E_DESKTOP_COMMAND")
	desktopDirectory := os.Getenv("GETTOK_NATIVE_E2E_DESKTOP_REPOSITORY")
	require.True(t, filepath.IsAbs(desktopDirectory), "Desktop repository must be explicit")
	desktop := startTestProcess(t, desktopCommand[0], desktopDirectory, nativeJoinedDesktopEnv(fixtureFile), desktopCommand[1:]...)
	require.NoError(t, desktop.wait(t, 15*time.Minute), desktop.output.text())
	nativeJoinedFinancialWitness(t, db, fixture)
	t.Log(`{"nativeSubscriptionJourney":"passed","payment":"sdk-evidence","gateway":"production","desktop":"actual"}`)
}

// nativeJoinedSeed creates only ordinary fixture configuration and a login account.
// Production password validation still authenticates the browser. No entitlement,
// application grant, managed credential or financial receipt is issued here.
func nativeJoinedSeed(t *testing.T, db *sql.DB) (nativeJoinedFixture, string) {
	t.Helper()
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	var entropy [32]byte
	_, err := rand.Read(entropy[:])
	require.NoError(t, err)
	password := base64.RawURLEncoding.EncodeToString(entropy[:])
	account := identity.User{}
	require.NoError(t, account.SetPassword(password))
	user, err := client.User.Create().SetEmail("native-joined@example.invalid").SetPasswordHash(account.PasswordHash).SetRole("user").SetStatus("active").SetBalance(100).SetConcurrency(8).Save(t.Context())
	require.NoError(t, err)
	group, err := client.Group.Create().SetName("Native joined synthetic").SetStatus("active").SetRateMultiplier(1).SetAllowedProtocols([]protocol.ProtocolID{protocol.ProtocolOpenAIChatCompletions}).Save(t.Context())
	require.NoError(t, err)
	plan, err := client.SubscriptionPlan.Create().SetName("Native synthetic monthly").SetPrice(10).SetMonthlyLimitUsd(10).SetCurrency("USD").Save(t.Context())
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO subscription_plan_groups(plan_id,group_id,rate_multiplier) VALUES($1,$2,1)`, plan.ID, group.ID)
	require.NoError(t, err)
	upstream, err := client.Provider.Create().SetName("Native bounded synthetic route").SetPlatform("openai").SetType("apikey").SetStatus("active").SetSchedulable(true).SetConcurrency(8).SetPriority(1).SetCredentials(map[string]any{
		"api_key": "synthetic-upstream-never-valid", "base_url": "http://127.0.0.1:18423",
		"upstream_protocols": []string{string(protocol.ProtocolOpenAIChatCompletions)},
		"model_mapping":      map[string]any{"gpt-5.1": "gpt-5.1"},
	}).Save(t.Context())
	require.NoError(t, err)
	_, err = client.ProviderGroup.Create().SetProviderID(upstream.ID).SetGroupID(group.ID).Save(t.Context())
	require.NoError(t, err)
	for key, value := range map[string]string{
		"registration_enabled": "false", "email_verify_enabled": "false", "login_agreement_enabled": "false",
		"turnstile_enabled": "false", "tencent_captcha_enabled": "false", "aliyun_captcha_enabled": "false",
		"backend_mode_enabled": "false", "bstats_enabled": "false", "site_name": "Native GetTok qualification",
	} {
		_, err = db.Exec(`INSERT INTO settings(key,value) VALUES($1,$2) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`, key, value)
		require.NoError(t, err)
	}
	return nativeJoinedFixture{Email: user.Email, Password: password, UserID: strconv.FormatInt(user.ID, 10), ModelID: "gpt-5.1", GroupID: strconv.FormatInt(group.ID, 10), MeteredCost: true}, strconv.FormatInt(plan.ID, 10)
}

// nativeJoinedCommand accepts an explicit argument vector for an owned test child.
// JSON preserves paths and arguments without shell interpolation. The caller
// supplies a local executable and receives no default production command.
func nativeJoinedCommand(t *testing.T, name string) []string {
	t.Helper()
	var command []string
	require.NoError(t, json.Unmarshal([]byte(os.Getenv(name)), &command), name+" must contain a JSON command array")
	require.NotEmpty(t, command)
	require.LessOrEqual(t, len(command), 16)
	for _, argument := range command {
		require.NotEmpty(t, argument)
		require.LessOrEqual(t, len(argument), 4096)
	}
	return command
}

// nativeJoinedWrite preserves synthetic credentials in one exclusive private file.
// Browser and Desktop inputs use separate files, preventing a reader from seeing
// partial replacement while the payment evidence supplies a new subscription ID.
func nativeJoinedWrite(t *testing.T, path string, value nativeJoinedFixture) {
	t.Helper()
	contents, err := json.Marshal(value)
	require.NoError(t, err)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = file.Write(contents)
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

// nativeJoinedConfig selects the ordinary runtime with disposable loopback owners.
// Its immutable local tariff remains fixed until application drain. Separate
// credentials authenticate the SDK command and native evidence boundaries.
func nativeJoinedConfig(t *testing.T, db *sql.DB, admin *url.URL, directory string, port int, host nativeJoinedPayment) *config.Config {
	t.Helper()
	redisBinary := os.Getenv("GETTOK_NATIVE_E2E_REDIS_SERVER")
	if redisBinary == "" {
		var err error
		redisBinary, err = exec.LookPath("redis-server")
		require.NoError(t, err, "real Redis is required")
	}
	redisPort := freeServerPort(t)
	cache := startTestProcess(t, redisBinary, directory, nil, "--bind", "127.0.0.1", "--port", strconv.Itoa(redisPort), "--save", "", "--appendonly", "no", "--protected-mode", "yes", "--dir", directory)
	require.Eventually(t, func() bool {
		select {
		case <-cache.done:
			t.Fatal("Redis exited before readiness")
		default:
		}
		connection, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", redisPort), 100*time.Millisecond)
		if err != nil {
			return false
		}
		_ = connection.Close()
		return true
	}, 10*time.Second, 25*time.Millisecond)
	var databaseName string
	require.NoError(t, db.QueryRow(`SELECT current_database()`).Scan(&databaseName))
	require.True(t, strings.HasPrefix(databaseName, "gettok_verification_"))
	databasePort, err := strconv.Atoi(admin.Port())
	require.NoError(t, err)
	password, _ := admin.User.Password()
	prices := filepath.Join(directory, "synthetic-prices.json")
	require.NoError(t, os.WriteFile(prices, []byte(`{"gpt-5.1":{"input_cost_per_token":0.001,"output_cost_per_token":0,"cache_read_input_token_cost":0,"cache_creation_input_token_cost":0}}`), 0o400))
	var secrets [96]byte
	_, err = rand.Read(secrets[:])
	require.NoError(t, err)
	settings := map[string]any{
		"config_version": 2, "timezone": "UTC",
		"server":          map[string]any{"host": "127.0.0.1", "port": port, "mode": "release"},
		"database":        map[string]any{"host": "127.0.0.1", "port": databasePort, "user": admin.User.Username(), "password": password, "dbname": databaseName, "sslmode": "disable", "max_open_conns": 24, "max_idle_conns": 2},
		"redis":           map[string]any{"host": "127.0.0.1", "port": redisPort, "pool_size": 16, "min_idle_conns": 0},
		"model_catalog":   map[string]any{"catalog_url": "", "supplement_file": prices},
		"auth":            map[string]any{"jwt": map[string]any{"secret": base64.RawURLEncoding.EncodeToString(secrets[:32])}},
		"security":        map[string]any{"secret_encryption_key": hex.EncodeToString(secrets[32:64]), "url_allowlist": map[string]any{"enabled": false, "allow_insecure_http": true, "allow_private_hosts": true}},
		"storage":         map[string]any{"dir": directory},
		"site":            map[string]any{"frontend_url": fmt.Sprintf("http://127.0.0.1:%d", port)},
		"log":             map[string]any{"level": "warn", "output": map[string]any{"to_stdout": true, "to_file": false}},
		"native_client":   map[string]any{"enabled": true, "origin": fmt.Sprintf("http://127.0.0.1:%d", port), "authority_epoch": base64.RawURLEncoding.EncodeToString(secrets[64:])},
		"native_payments": map[string]any{"enabled": true, "checkout_enabled": true, "host_url": host.HostURL, "application_id": host.Scope.ApplicationID, "payment_account_id": host.Scope.PaymentAccountID, "environment": host.Scope.Environment, "producer_namespace": host.ProducerNamespace, "service_secret_env": "GETTOK_JOINED_SERVICE_SECRET", "callback_secret_env": "GETTOK_JOINED_CALLBACK_SECRET", "catalog_file": host.CatalogFile, "qualification_profile": "synthetic_usd_v1"},
	}
	contents, err := yaml.Marshal(settings)
	require.NoError(t, err)
	path := filepath.Join(directory, "config.yaml")
	require.NoError(t, os.WriteFile(path, contents, 0o600))
	t.Setenv("CONFIG_FILE", path)
	t.Setenv("DATA_DIR", directory)
	t.Setenv("GETTOK_JOINED_SERVICE_SECRET", host.ServiceSecret)
	t.Setenv("GETTOK_JOINED_CALLBACK_SECRET", host.CallbackSecret)
	loaded, err := config.Load()
	require.NoError(t, err)
	return loaded
}

// nativeJoinedReady waits for the actual HTTP lifecycle to accept requests.
// Every probe has a short budget and closes its body. Failure leaves cleanup
// responsible for canceling the application and reaping its owned processes.
func nativeJoinedReady(t *testing.T, origin string) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	require.Eventually(t, func() bool {
		response, err := client.Get(origin + "/health")
		if err != nil {
			return false
		}
		_, readErr := io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		closeErr := response.Body.Close()
		return readErr == nil && closeErr == nil && response.StatusCode == http.StatusOK
	}, 90*time.Second, 100*time.Millisecond)
}

// nativeJoinedDesktopEnv passes only explicit runtime and genuine keychain inputs.
// The Desktop launcher creates its own isolated home and application profile.
// Neither browser session material nor native tokens cross this fixture boundary.
func nativeJoinedDesktopEnv(fixture string) []string {
	values := []string{"GETTOK_NATIVE_E2E_FIXTURE=" + fixture}
	for _, key := range []string{"DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "XDG_CURRENT_DESKTOP", "DESKTOP_SESSION", "XDG_RUNTIME_DIR", "GETTOK_NATIVE_E2E_PNPM", "GETTOK_NATIVE_E2E_PLAYWRIGHT", "ELECTRON_OVERRIDE_DIST_PATH", "GETTOK_NATIVE_E2E_BROWSER", "GETTOK_NATIVE_E2E_TMP"} {
		if value := os.Getenv(key); value != "" {
			values = append(values, key+"="+value)
		}
	}
	return values
}

// nativeJoinedFinancialWitness observes original paid custody after actual work.
// The positive wallet remains unchanged while the two measured requests debit
// their original interval. The final acknowledged Desktop withdrawal denies
// every application grant, independently of asynchronous key tombstone cleanup.
func nativeJoinedFinancialWitness(t *testing.T, db *sql.DB, fixture nativeJoinedFixture) {
	t.Helper()
	var balance, usage, actual, covered, operator string
	require.NoError(t, db.QueryRow(`SELECT balance::text FROM users WHERE id=$1`, fixture.UserID).Scan(&balance))
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd::text FROM user_subscriptions WHERE id=$1 AND user_id=$2`, fixture.SubscriptionID, fixture.UserID).Scan(&usage))
	require.NoError(t, db.QueryRow(`SELECT COALESCE(SUM(actual_cost_usd),0)::text,COALESCE(SUM(customer_covered_usd),0)::text,COALESCE(SUM(operator_covered_usd),0)::text FROM gettok_native_admissions WHERE user_id=$1 AND grant_id=$2 AND state='settled'`, fixture.UserID, fixture.SubscriptionID).Scan(&actual, &covered, &operator))
	for _, item := range []struct {
		value string
		want  float64
	}{{balance, 100}, {usage, 5}, {actual, 5}, {covered, 5}, {operator, 0}} {
		number, err := strconv.ParseFloat(item.value, 64)
		require.NoError(t, err)
		require.Equal(t, item.want, number)
	}
	var applied, active int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM gettok_native_payment_receipts WHERE disposition='applied'`).Scan(&applied))
	require.Positive(t, applied)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM gettok_native_grants WHERE user_id=$1 AND revoked_at IS NULL`, fixture.UserID).Scan(&active))
	require.Zero(t, active)
}

// nativeJoinedStopPaymentHost drains SDK children before native HTTP shutdown.
// The original process fixture retains the final forced-reap obligation. A
// failed or timed-out graceful drain fails qualification instead of reporting
// that accepted callbacks completed after their native owner was closed.
func nativeJoinedStopPaymentHost(t *testing.T, host *testProcess) {
	t.Helper()
	select {
	case <-host.done:
		if host.err != nil {
			t.Errorf("payment host exited unsuccessfully: %v", host.err)
		}
		return
	default:
	}
	if err := host.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Errorf("payment host stop failed: %v", err)
		return
	}
	select {
	case <-host.done:
		if host.err != nil {
			t.Errorf("payment host drain failed: %v", host.err)
		}
	case <-time.After(30 * time.Second):
		t.Error("payment host drain exceeded its shutdown budget")
	}
}

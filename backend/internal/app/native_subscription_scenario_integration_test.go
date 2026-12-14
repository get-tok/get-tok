//go:build integration && native_subscriptions && embed

package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/felixge/httpsnoop"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/billing/pricing"
	"github.com/TokenFlux/TokenRouter/internal/config"
	gatewayhttp "github.com/TokenFlux/TokenRouter/internal/gateway/httpapi"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	paymenthttp "github.com/TokenFlux/TokenRouter/internal/payment/httpapi"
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
// Browser purchase commits before the payment SDK drains and Desktop authorizes.
// After Desktop exhausts the allowance, a fresh browser opens the plan link that
// refusals publish (the configured origin plus nativeUpgradePath), signs in and
// must land on the plan table with the exhausted current plan. Desktop revokes
// its grants when it finishes, so the link is built from the same production
// constant rather than read from a later refusal.
// Other children finish before the application drains and disposable storage
// closes. A missing real OS keychain fails qualification; the fixture never
// substitutes an insecure credential store.

const (
	// nativeJoinedDenialCaptureLimit bounds the original error response copy.
	nativeJoinedDenialCaptureLimit = 256 * 1024

	// nativeJoinedInputCaptureLimit bounds private diagnostic storage independently of
	// purchased input admission; neither the real handler nor its limit uses it.
	nativeJoinedInputCaptureLimit = 1 << 20

	// nativeJoinedDesktopBudget bounds how long the parent test waits for the
	// actual Desktop child to exit. Desktop team launch runs five sequential
	// OpenCode model probes of about 95 seconds each, so a passing journey takes
	// 25 minutes or more. The budget stays below the 80-minute -test.timeout in
	// native-subscriptions.yml, so an expired wait fails with captured Desktop
	// output and still runs test cleanup instead of aborting the binary.
	nativeJoinedDesktopBudget = 70 * time.Minute

	// nativeJoinedModelCatalog fixes the synthetic tariff in the ordinary catalog
	// source. Explicit free output and cache buckets cannot inherit commercial rates.
	nativeJoinedModelCatalog = `{
  "openai": {
    "id": "openai",
    "models": {
      "gpt-5.1": {
        "id": "gpt-5.1", "type": "chat", "name": "Native synthetic gpt-5.1",
        "capabilities": {
          "tools": {"supported": true},
          "reasoning": {"supported": true, "effort": ["none", "low", "medium", "high"]}
        },
        "modalities": {"input": ["text"], "output": ["text"]},
        "limit": {"context": 400000, "input": 272000, "output": 128000},
        "cost": {"text": {
          "input": {"price": 1000, "cache": {"read": 0, "write": 0}},
          "output": {"price": 0}
        }}
      }
    }
  }
}`
)

// nativeJoinedProfile carries a named, authorized group for the same synthetic model.
type nativeJoinedProfile struct {
	GroupID   string `json:"groupId"`   // Exact native routing group identity.
	GroupName string `json:"groupName"` // Backend-owned display name to observe in Desktop.
}

// nativeJoinedFixture gives the browser and Desktop synthetic user inputs only.
type nativeJoinedFixture struct {
	Origin         string                `json:"origin"`         // canonical application loopback origin
	Email          string                `json:"email"`          // synthetic invalid-domain login identity
	Password       string                `json:"password"`       // ordinary synthetic password credential
	UserID         string                `json:"userId"`         // decimal native account identity
	ModelID        string                `json:"modelId"`        // fixed qualified synthetic model
	GroupID        string                `json:"groupId"`        // decimal native routing group
	Profiles       []nativeJoinedProfile `json:"profiles"`       // ordered Economy and Standard fixture groups
	SubscriptionID string                `json:"subscriptionId"` // evidence-issued paid grant identity
	CheckoutOrigin string                `json:"checkoutOrigin"` // exact synthetic HTTPS origin
	MeteredCost    bool                  `json:"meteredCost"`    // actual native settlement witness
	DenialWitness  string                `json:"denialWitness"`  // private original refusal observation
}

// nativeJoinedDenialCapture retains a bounded copy without changing stream writes.
type nativeJoinedDenialCapture struct {
	body     []byte // bounded original body bytes
	overflow bool   // original body exceeded capture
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

// nativeJoinedEvidenceReceive supplies only the receipt port for the HTTP
// assembly regression. It records ingress bytes without inserting any native
// financial state; the joined browser journey separately requires real custody.
type nativeJoinedEvidenceReceive func(context.Context, []byte, string, string) (payment.NativeEvidenceReceipt, error)

// nativeJoinedPublicSettings supplies empty public browser data to the embedded middleware regression.
type nativeJoinedPublicSettings struct{}

// nativeJoinedInputCapture retains only a bounded private prefix of consumed
// bytes. data contains already-read input while read counts the full stream;
// neither field changes how many bytes the original handler receives.
type nativeJoinedInputCapture struct {
	data []byte // private observed prefix
	read int    // consumed byte count
}

// Receive delegates to the explicit test observation of the actual handler's authenticated ingress.
func (receive nativeJoinedEvidenceReceive) Receive(ctx context.Context, raw []byte, digest, key string) (payment.NativeEvidenceReceipt, error) {
	return receive(ctx, raw, digest, key)
}

// GetPublicSettingsForInjection permits the pre-fix SPA branch to render normally so it cannot mask a routing regression with a panic.
func (nativeJoinedPublicSettings) GetPublicSettingsForInjection(context.Context) (any, error) {
	return map[string]any{}, nil
}

// TestNativePaymentEvidenceEmbeddedRoutes assembles both frontend middleware
// modes with the actual private evidence handler. Browser or missing authority
// must reach that handler's rejection, and only the separate service bearer can
// pass original bytes, digest and detached correlation to the receipt port.
// This boundary test proves no financial effect; the real journey below still
// requires the SDK delivery and native SQL commit before an active allowance.
func TestNativePaymentEvidenceEmbeddedRoutes(t *testing.T) {
	frontend, err := web.NewFrontendServer(nativeJoinedPublicSettings{})
	require.NoError(t, err)
	const raw = "{\n  \"messageId\": \"synthetic-receipt-boundary\"\n}\n"
	const key = "native:1:synthetic-receipt-boundary"
	const secret = "synthetic-private-callback-secret-0000000000"
	sum := sha256.Sum256([]byte(raw))
	digest := hex.EncodeToString(sum[:])
	receipt := payment.NativeEvidenceReceipt{MessageID: "synthetic-receipt-boundary", BodyDigest: digest, Disposition: "observed"}
	for name, middleware := range map[string]gin.HandlerFunc{"injected": frontend.Middleware(), "static": web.ServeEmbeddedFrontend()} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			receiver := nativeJoinedEvidenceReceive(func(_ context.Context, body []byte, receivedDigest, receivedKey string) (payment.NativeEvidenceReceipt, error) {
				calls++
				require.Equal(t, raw, string(body))
				require.Equal(t, digest, receivedDigest)
				require.Equal(t, key, receivedKey)
				return receipt, nil
			})
			handler := paymenthttp.NewNativePaymentsHandler(nil, receiver, secret)
			router := gin.New()
			router.Use(middleware)
			router.POST("/internal/payments/evidence", handler.Evidence)
			for _, bearer := range []string{"", "Bearer synthetic-browser-credential", "Bearer " + secret} {
				request := httptest.NewRequest(http.MethodPost, "/internal/payments/evidence", strings.NewReader(raw))
				request.Header.Set("Authorization", bearer)
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("X-Payments-Contract", "1")
				request.Header.Set("X-Payments-Body-Digest", digest)
				request.Header.Set("X-GetTok-Purchase-Key", base64.RawURLEncoding.EncodeToString([]byte(key)))
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				require.Equal(t, "1", response.Header().Get("X-Payments-Contract"))
				if bearer != "Bearer "+secret {
					require.Equal(t, http.StatusUnauthorized, response.Code)
					require.Zero(t, calls, "unauthorized evidence must never reach native custody")
					continue
				}
				require.Equal(t, http.StatusOK, response.Code)
				require.Contains(t, response.Header().Get("Content-Type"), "application/json")
				var actual map[string]string
				require.NoError(t, json.Unmarshal(response.Body.Bytes(), &actual))
				require.Equal(t, map[string]string{"messageId": receipt.MessageID, "bodyDigest": receipt.BodyDigest}, actual)
				require.Equal(t, 1, calls)
			}
		})
	}
}

// TestNativeSubscriptionFixtureCatalog distinguishes a supplement from a catalog
// source. The commercial fallback remains unqualified, while the fixture's local
// publication must establish its exact charge amounts through ordinary billing.
func TestNativeSubscriptionFixtureCatalog(t *testing.T) {
	t.Run("server denial witness", nativeJoinedDenialWitness)
	groupID := int64(1)
	terms := billing.NativePaidTerms{
		PlanName: "Catalog regression", OfferID: "catalog-regression", OfferVersion: "1", PolicyVersion: "1",
		GroupIDs: []int64{groupID}, GroupRates: map[int64]float64{groupID: 1}, Models: []string{"gpt-5.1"},
		MaxInputBytes: 10000, MaxOutputTokens: 32, MaxAccepted: 1, MaxRequestCostUSD: 10,
	}
	require.NoError(t, terms.Validate())
	t.Run("supplement retains commercial tariff", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Storage.Dir = t.TempDir()
		cfg.ModelCatalog.SupplementFile = filepath.Join(cfg.Storage.Dir, "synthetic-prices.json")
		require.NoError(t, os.WriteFile(cfg.ModelCatalog.SupplementFile, []byte(`{"gpt-5.1":{"input_cost_per_token":0.001,"output_cost_per_token":0,"cache_read_input_token_cost":0,"cache_creation_input_token_cost":0}}`), 0o400))
		resolved := nativeJoinedPriceResolver(t, cfg).Resolve(t.Context(), billing.PricingInput{Model: "gpt-5.1", GroupID: &groupID})
		require.NotNil(t, resolved.BasePricing)
		require.NotEqual(t, 0.001, resolved.BasePricing.InputPricePerToken)
		require.NotEmpty(t, resolved.BasePricing.ServiceTierPrices)
		_, err := billing.NativeTextCostUpperBound(resolved, terms, groupID)
		require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	})
	t.Run("local catalog establishes synthetic tariff", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Storage.Dir = t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(cfg.Storage.Dir, "models_dev_catalog_v2.json"), []byte(nativeJoinedModelCatalog), 0o400))
		resolved := nativeJoinedPriceResolver(t, cfg).Resolve(t.Context(), billing.PricingInput{Model: "gpt-5.1", GroupID: &groupID})
		nativeJoinedAssertTariff(t, resolved, terms, groupID)
	})
}

// TestNativeJoinedInputObserver streams private synthetic input past the capture
// boundary. The original reader, closer and SSE writer remain authoritative,
// while serialized diagnostics contain only fixed numeric and boolean fields.
func TestNativeJoinedInputObserver(t *testing.T) {
	const sentinel = "PRIVATE-NATIVE-INPUT-SENTINEL"
	// Keep the complete sentinel inside the private prefix at its exact ceiling.
	raw := strings.Repeat(" ", nativeJoinedInputCaptureLimit-len(sentinel)) + sentinel + "-unread-suffix"
	source, err := os.CreateTemp(t.TempDir(), "private-body")
	require.NoError(t, err)
	// Close the fixture even after an early assertion failure; the handler may
	// already have closed this same descriptor during the successful path.
	t.Cleanup(func() { _ = source.Close() })
	_, err = source.WriteString(raw)
	require.NoError(t, err)
	_, err = source.Seek(0, io.SeekStart)
	require.NoError(t, err)
	writer := httptest.NewRecorder()
	var summary []byte
	handler := nativeJoinedObserveInput(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Same(t, writer, w)
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		require.Equal(t, sha256.Sum256([]byte(raw)), sha256.Sum256(body))
		require.NoError(t, r.Body.Close())
		w.Header().Set("Content-Type", "text/event-stream")
		_, writeErr := io.WriteString(w, "data: unchanged\n\n")
		require.NoError(t, writeErr)
		flusher, ok := w.(http.Flusher)
		require.True(t, ok)
		flusher.Flush()
	}), func(value []byte) { summary = value })
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", source)
	request.Header.Set("Authorization", "Bearer "+identity.NativeKeyPrefix+sentinel)
	request.ContentLength = int64(len(raw))
	handler.ServeHTTP(writer, request)
	_, err = source.Stat()
	require.ErrorIs(t, err, os.ErrClosed)
	require.True(t, writer.Flushed)
	require.Equal(t, "data: unchanged\n\n", writer.Body.String())
	require.NotContains(t, string(summary), sentinel)
	var observed map[string]any
	require.NoError(t, json.Unmarshal(summary, &observed))
	require.Equal(t, float64(len(raw)), observed["bytesRead"])
	require.Equal(t, float64(len(raw)), observed["declaredContentLength"])
	require.Equal(t, true, observed["truncated"])
	require.Equal(t, true, observed["nativeCredentialPresent"])
	require.Len(t, observed, 9)
	for _, value := range observed {
		_, numeric := value.(float64)
		_, boolean := value.(bool)
		require.True(t, numeric || boolean)
	}
}

// TestNativeJoinedDesktopEnv preserves the operator's explicit package-manager
// launch setting without forwarding unrelated credentials. An optional fixture
// script exercises the same Go child boundary with the real Desktop startup.
func TestNativeJoinedDesktopEnv(t *testing.T) {
	t.Setenv("pnpm_config_verify_deps_before_run", "false")
	require.Contains(
		t,
		nativeJoinedDesktopEnv("TEST-fixture.json"),
		"pnpm_config_verify_deps_before_run=false",
	)

	t.Run("explicit enabled setting", func(t *testing.T) {
		t.Setenv("pnpm_config_verify_deps_before_run", "true")
		require.Contains(
			t,
			nativeJoinedDesktopEnv("TEST-fixture.json"),
			"pnpm_config_verify_deps_before_run=true",
		)
	})
	t.Run("unset setting stays absent", func(t *testing.T) {
		t.Setenv("pnpm_config_verify_deps_before_run", "")
		for _, value := range nativeJoinedDesktopEnv("TEST-fixture.json") {
			require.False(t, strings.HasPrefix(value, "pnpm_config_verify_deps_before_run="))
		}
	})
	t.Run("unrelated credential stays absent", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "TEST-not-inherited")
		for _, value := range nativeJoinedDesktopEnv("TEST-fixture.json") {
			require.False(t, strings.HasPrefix(value, "OPENAI_API_KEY="))
		}
	})

	script := os.Getenv("GETTOK_NATIVE_E2E_STARTUP_SMOKE_SCRIPT")
	if script == "" {
		return
	}
	require.True(t, filepath.IsAbs(script))
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	process := startTestProcess(
		t, node, filepath.Dir(script),
		nativeJoinedDesktopEnv("TEST-startup-fixture.json"),
		"--", script,
	)
	// The ordinary startup and owned shutdown budgets fit within this smoke cap.
	require.NoError(t, process.wait(t, 5*time.Minute), process.output.text())
	require.Contains(t, process.output.text(), `"passed":true`)
	t.Log(process.output.text())
}

// TestNativeSubscriptionDesktopJourney buys a paid interval through the rendered
// application, then drains the payment SDK before actual Desktop executes its
// recipients. Native SQL observations verify fulfillment, settlement and final
// withdrawal while paid usage remains independent of payment-host availability.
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
	root := nativeJoinedRoot(t)
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	port := nativeJoinedPort(t)
	fixture, plan := nativeJoinedSeed(t, db)
	require.Len(t, fixture.Profiles, 2)
	fixture.Origin = fmt.Sprintf("http://127.0.0.1:%d", port)
	readyFile := filepath.Join(directory, "payment-ready.json")
	host := startTestProcess(t, node, directory, []string{
		"GETTOK_NATIVE_PAYMENT_SYNTHETIC=true",
		"GETTOK_PAYMENTS_TEST_DATABASE_URL=" + paymentURL.String(),
		"GETTOK_NATIVE_E2E_CALLBACK_ORIGIN=" + fixture.Origin,
		"GETTOK_NATIVE_E2E_GROUP_ID=" + fixture.GroupID,
		"GETTOK_NATIVE_E2E_SECONDARY_GROUP_ID=" + fixture.Profiles[1].GroupID,
		"GETTOK_NATIVE_E2E_PLAN_ID=" + plan,
		"GETTOK_NATIVE_E2E_PAYMENT_READY_FILE=" + readyFile,
	}, "--", filepath.Join(root, "integrations/payments-host/dist/test/synthetic-host.js"))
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
	application.Server.Handler = nativeJoinedObserveInput(application.Server.Handler, func(summary []byte) { t.Log(string(summary)) })
	fixture.DenialWitness = filepath.Join(directory, "native-denial-witness.json")
	application.Server.Handler = nativeJoinedObserveDenials(t, application.Server.Handler, fixture.DenialWitness)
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
	browserFile := filepath.Join(directory, "browser-input.json")
	nativeJoinedWrite(t, browserFile, fixture)
	browser := startTestProcess(t, node, directory, []string{"GETTOK_NATIVE_E2E_FIXTURE=" + browserFile, "GETTOK_NATIVE_E2E_BROWSER=" + os.Getenv("GETTOK_NATIVE_E2E_BROWSER")}, "--", filepath.Join(root, "frontend/scripts/test-native-purchase.mjs"))
	require.NoError(t, browser.wait(t, 2*time.Minute), browser.output.text())
	require.Contains(t, browser.output.text(), `"nativePurchaseBrowser":"passed"`)
	require.NoError(t, db.QueryRow(`SELECT cycle.grant_id::text FROM gettok_native_paid_cycles cycle JOIN gettok_native_purchases purchase ON purchase.id=cycle.purchase_id WHERE purchase.user_id=$1 AND purchase.state='active'`, fixture.UserID).Scan(&fixture.SubscriptionID))
	paidIdentity := nativeJoinedPaidIdentity(t, db, fixture)
	nativeJoinedPaidTariff(t, cfg, fixture, paidIdentity)
	// Paid custody is already committed. Drain the SDK before Desktop starts so
	// inference, restarts and exhaustion must use native state without a payment
	// host or a direct provider fallback; the original cleanup remains idempotent.
	nativeJoinedStopPaymentHost(t, host)
	select {
	case <-host.done:
		require.NoError(t, host.err)
	default:
		t.Fatal("payment host must finish draining before Desktop qualification")
	}
	t.Log(`{"nativePaymentHost":"stopped","phase":"before-desktop"}`)
	fixtureFile := filepath.Join(directory, "desktop-input.json")
	nativeJoinedWrite(t, fixtureFile, fixture)
	desktopDirectory := filepath.Join(root, "desktop-fixture")
	desktop := startTestProcess(t, node, desktopDirectory, nativeJoinedDesktopEnv(fixtureFile), "--", filepath.Join(desktopDirectory, "scripts/e2e/gettok-native-desktop.mts"))
	// This aggregate test budget covers actual CLI launches with their model
	// probes, restart, cancellation, refusal and retained analytics. Keep each
	// consumer operation's own deadline.
	require.NoError(t, desktop.wait(t, nativeJoinedDesktopBudget), desktop.output.text())
	nativeJoinedFinancialWitness(t, db, fixture, paidIdentity)
	// The exhausted payer follows the refusal's plan link into the cabinet; the
	// policy test pins that refusals publish exactly this link. CI retains the
	// screenshot beside the other qualification evidence.
	screenshot := filepath.Join(directory, "native-upgrade-cabinet.png")
	if evidence := os.Getenv("GETTOK_NATIVE_E2E_TMP"); evidence != "" {
		screenshot = filepath.Join(evidence, "native-upgrade-cabinet.png")
	}
	upgrade := startTestProcess(t, node, directory, []string{"GETTOK_NATIVE_E2E_FIXTURE=" + browserFile, "GETTOK_NATIVE_E2E_STEP=upgrade", "GETTOK_NATIVE_E2E_UPGRADE_URL=" + cfg.NativeClient.Origin + nativeUpgradePath, "GETTOK_NATIVE_E2E_SCREENSHOT=" + screenshot, "GETTOK_NATIVE_E2E_BROWSER=" + os.Getenv("GETTOK_NATIVE_E2E_BROWSER")}, "--", filepath.Join(root, "frontend/scripts/test-native-purchase.mjs"))
	require.NoError(t, upgrade.wait(t, 2*time.Minute), upgrade.output.text())
	require.Contains(t, upgrade.output.text(), `"nativeUpgradeBrowser":"passed"`)
	t.Log(`{"nativeSubscriptionJourney":"passed","payment":"sdk-evidence","gateway":"production","desktop":"actual","upgradePage":"exhausted"}`)
}

// nativeJoinedObserveInput observes only bytes the real handler consumes from
// the first matching requests. The tee retains a private prefix, while its
// writer always accepts the full read and the original closer remains attached.
// The response writer passes through unchanged, preserving streaming interfaces.
// After the handler returns, only fixed predicate results and byte counts leave
// this helper; partial captured JSON never establishes validity or admission.
func nativeJoinedObserveInput(next http.Handler, emit func([]byte)) http.Handler {
	var observed atomic.Uint32
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep the observation count finite; requests outside this diagnostic window
		// still reach the original handler without a body wrapper.
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") || observed.Add(1) > 32 {
			next.ServeHTTP(w, r)
			return
		}
		capture := &nativeJoinedInputCapture{}
		declaredContentLength := r.ContentLength
		credential := strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+identity.NativeKeyPrefix)
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(r.Body, capture), r.Body}
		next.ServeHTTP(w, r)
		var fields map[string]json.RawMessage
		complete := capture.read == len(capture.data)
		decoded := complete && json.Unmarshal(capture.data, &fields) == nil
		var model string
		// Malformed model JSON remains private and evaluates false; only its
		// equality result enters the finite diagnostic summary alongside counts.
		_ = json.Unmarshal(fields["model"], &model)
		// Match the fixture's purchased ceiling without changing any request limit.
		bounded, _, _, boundErr := boundNativeChat(capture.data, 32000)
		// These fixed integer and boolean values always support JSON encoding, so
		// serialization cannot fail or include captured request and credential strings.
		summary, _ := json.Marshal(map[string]any{
			"bytesRead":               capture.read,
			"declaredContentLength":   declaredContentLength,
			"truncated":               !complete,
			"normalizedBoundedBytes":  len(bounded),
			"nativeChatFields":        decoded && nativeChatFields(fields),
			"nativeTextMessages":      decoded && nativeTextMessages(fields["messages"]),
			"boundNativeChat":         complete && boundErr == nil,
			"modelMatchesFixture":     decoded && model == "gpt-5.1",
			"nativeCredentialPresent": credential,
		})
		emit(summary)
	})
}

// nativeJoinedObserveDenials retains only the original terminal owner response
// and its committed server-generated request ID. Desktop must join this receipt
// to the same current-turn structured API error; the receipt alone proves no turn.
// Request bodies are untouched, including refusals before admission reads them.
// The HTTP wrapper preserves streaming interfaces and bounds response capture.
func nativeJoinedObserveDenials(t *testing.T, next http.Handler, filename string) http.Handler {
	t.Helper()
	requestIDPattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	paidRefusal := func(status int, response *nativeJoinedDenialCapture) string {
		if status != http.StatusPaymentRequired || response.overflow {
			return ""
		}
		var envelope struct {
			Error struct {
				Type string `json:"type"`
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(response.body, &envelope) != nil ||
			envelope.Error.Type != "insufficient_quota" || envelope.Error.Code != "native_subscription_allowance_exhausted" {
			return ""
		}
		return envelope.Error.Code
	}
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/chat/completions" {
			next.ServeHTTP(w, request)
			return
		}
		var responseBody nativeJoinedDenialCapture
		status, requestID := 0, ""
		// Capture the header at the first final response, never from the incoming
		// request or a later Header mutation that the client cannot receive.
		commit := func(code int) {
			if status != 0 || code < http.StatusOK {
				return
			}
			status = code
			ids := w.Header().Values("X-TokenRouter-Request-ID")
			if len(ids) == 1 && requestIDPattern.MatchString(ids[0]) {
				requestID = ids[0]
			}
		}
		writer := httpsnoop.Wrap(w, httpsnoop.Hooks{
			WriteHeader: func(next httpsnoop.WriteHeaderFunc) httpsnoop.WriteHeaderFunc {
				return func(code int) {
					commit(code)
					next(code)
				}
			},
			Write: func(next httpsnoop.WriteFunc) httpsnoop.WriteFunc {
				return func(body []byte) (int, error) {
					commit(http.StatusOK)
					n, err := next(body)
					_, _ = responseBody.Write(body[:n])
					return n, err
				}
			},
			Flush: func(next httpsnoop.FlushFunc) httpsnoop.FlushFunc {
				return func() {
					commit(http.StatusOK)
					next()
				}
			},
		})
		next.ServeHTTP(writer, request)
		code := paidRefusal(status, &responseBody)
		if code == "" || requestID == "" {
			return
		}
		evidence, err := json.Marshal(map[string]any{
			"requestId": requestID, "status": status, "code": code,
			"observedAt": time.Now().UTC().Format(time.RFC3339Nano),
		})
		if err == nil {
			// Publish only a complete private witness. A direct WriteFile can expose
			// a truncated JSON file while the Desktop reader is polling it.
			var temporary *os.File
			temporary, err = os.CreateTemp(filepath.Dir(filename), ".native-denial-witness-*")
			if err == nil {
				temporaryName := temporary.Name()
				defer func() {
					if removeErr := os.Remove(temporaryName); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
						t.Errorf("native denial witness temporary file cleanup failed: %v", removeErr)
					}
				}()
				if err = temporary.Chmod(0o600); err == nil {
					_, err = temporary.Write(evidence)
				}
				if err == nil {
					err = temporary.Sync()
				}
				err = errors.Join(err, temporary.Close())
				if err == nil {
					err = os.Rename(temporaryName, filename)
				}
				if err == nil {
					var directory *os.File
					directory, err = os.Open(filepath.Dir(filename))
					if err == nil {
						err = errors.Join(directory.Sync(), directory.Close())
					}
				}
			}
		}
		if err != nil {
			t.Errorf("native denial witness could not be retained: %v", err)
		}
	})
}

// Write retains at most 256 KiB and reports the original consumed byte count.
// Overflow invalidates this observation without truncating or rejecting bytes
// delivered to the real handler or its original response writer.
func (capture *nativeJoinedDenialCapture) Write(body []byte) (int, error) {
	remaining := nativeJoinedDenialCaptureLimit - len(capture.body)
	capture.body = append(capture.body, body[:min(len(body), remaining)]...)
	capture.overflow = capture.overflow || len(body) > remaining
	return len(body), nil
}

// nativeJoinedDenialWitness qualifies the owner response independently of body
// admission. Only the committed server request ID is retained; the consumer must
// prove the active turn from the same structured API error before joining it.
func nativeJoinedDenialWitness(t *testing.T) {
	const requestID = "12345678-1234-4234-8234-123456789abc"
	const otherID = "22345678-1234-4234-8234-123456789abc"
	const prompt = `{"messages":[{"role":"user","content":"private-prompt"}]}`
	const rejected = `{"error":{"type":"insufficient_quota","code":"native_subscription_allowance_exhausted","message":"private-response","param":null}}`
	const capacityRefusal = `{"error":{"type":"rate_limit_error","code":"NATIVE_ALLOWANCE_UNAVAILABLE","message":"private-response","param":null}}`
	validIDs := []string{requestID}
	checkWitness := func(t *testing.T, filename string) {
		t.Helper()
		evidence, err := os.ReadFile(filename)
		require.NoError(t, err)
		var observed map[string]any
		require.NoError(t, json.Unmarshal(evidence, &observed))
		require.Len(t, observed, 4)
		require.Equal(t, requestID, observed["requestId"])
		require.Equal(t, float64(http.StatusPaymentRequired), observed["status"])
		require.Equal(t, "native_subscription_allowance_exhausted", observed["code"])
		observedAt, ok := observed["observedAt"].(string)
		require.True(t, ok)
		instant, err := time.Parse(time.RFC3339Nano, observedAt)
		require.NoError(t, err)
		require.WithinDuration(t, time.Now(), instant, 5*time.Second)
		for _, private := range []string{"private-prompt", "private-response", "private-credential", "private-unknown", "private-forged-id", otherID} {
			require.NotContains(t, string(evidence), private)
		}
		info, err := os.Stat(filename)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		entries, err := os.ReadDir(filepath.Dir(filename))
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.Equal(t, filepath.Base(filename), entries[0].Name())
	}
	for _, scenario := range []struct {
		name        string   // individual owner response boundary
		status      int      // original handler status
		body        string   // original response bytes
		ids         []string // response IDs before commit
		afterCommit string   // later header mutation, not sent to the client
		readBody    bool     // the original owner chooses whether to read
		witness     bool     // exact owner refusal is expected
	}{
		{"before body read", http.StatusPaymentRequired, rejected, validIDs, "", false, true},
		{"after admission read", http.StatusPaymentRequired, rejected, validIDs, "", true, true},
		{"header changed after commit", http.StatusPaymentRequired, rejected, validIDs, otherID, false, true},
		{"header supplied after commit", http.StatusPaymentRequired, rejected, nil, requestID, false, false},
		{"incoming header alone", http.StatusPaymentRequired, rejected, nil, "", false, false},
		{"malformed response ID", http.StatusPaymentRequired, rejected, []string{"not-a-uuid"}, "", false, false},
		{"duplicate response IDs", http.StatusPaymentRequired, rejected, []string{requestID, requestID}, "", false, false},
		{"comma separated response IDs", http.StatusPaymentRequired, rejected, []string{requestID + "," + otherID}, "", false, false},
		{"noncanonical response ID", http.StatusPaymentRequired, rejected, []string{strings.ToUpper(requestID)}, "", false, false},
		{"old subscription code", http.StatusPaymentRequired, strings.Replace(rejected, "native_subscription_allowance_exhausted", "USAGE_LIMIT_EXCEEDED", 1), validIDs, "", false, false},
		{"successful stream", http.StatusOK, rejected, validIDs, "", false, false},
		{"retryable capacity refusal", http.StatusTooManyRequests, capacityRefusal, validIDs, "", false, false},
		{"paid code with retryable status", http.StatusTooManyRequests, rejected, validIDs, "", false, false},
		{"capacity code with terminal status", http.StatusPaymentRequired, capacityRefusal, validIDs, "", false, false},
		{"legacy envelope", http.StatusPaymentRequired, `{"code":"USAGE_LIMIT_EXCEEDED"}`, validIDs, "", false, false},
		{"wrong error type", http.StatusPaymentRequired, strings.Replace(rejected, "insufficient_quota", "rate_limit_error", 1), validIDs, "", false, false},
		{"invalid JSON response", http.StatusPaymentRequired, `{`, validIDs, "", false, false},
		{"oversized response", http.StatusPaymentRequired, strings.Replace(rejected, "private-response", strings.Repeat("x", nativeJoinedDenialCaptureLimit), 1), validIDs, "", false, false},
		{"unknown response fields are not evidence", http.StatusPaymentRequired, strings.TrimSuffix(rejected, "}") + `,"requestId":"private-forged-id","unknown":"private-unknown"}`, validIDs, "", false, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "denial.json")
			next := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if scenario.readBody {
					body, err := io.ReadAll(request.Body)
					require.NoError(t, err)
					require.Equal(t, prompt, string(body))
				}
				for _, id := range scenario.ids {
					w.Header().Add("X-TokenRouter-Request-ID", id)
				}
				w.Header().Set("X-Original-Handler", "retained")
				w.WriteHeader(scenario.status)
				if scenario.afterCommit != "" {
					w.Header().Set("X-TokenRouter-Request-ID", scenario.afterCommit)
				}
				_, err := io.WriteString(w, scenario.body)
				require.NoError(t, err)
				require.Implements(t, (*http.Flusher)(nil), w)
				require.NoError(t, http.NewResponseController(w).Flush())
			})
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(prompt))
			request.Header.Set("Authorization", "Bearer private-credential")
			request.Header.Set("X-TokenRouter-Request-ID", otherID)
			originalBody := request.Body
			response := httptest.NewRecorder()
			nativeJoinedObserveDenials(t, next, filename).ServeHTTP(response, request)
			require.True(t, originalBody == request.Body)
			if !scenario.readBody {
				remaining, err := io.ReadAll(request.Body)
				require.NoError(t, err)
				require.Equal(t, prompt, string(remaining))
			}
			require.NoError(t, request.Body.Close())
			require.Equal(t, scenario.status, response.Code)
			require.Equal(t, scenario.body, response.Body.String())
			require.Equal(t, "retained", response.Header().Get("X-Original-Handler"))
			require.True(t, response.Flushed)
			if scenario.witness {
				checkWitness(t, filename)
			} else {
				_, err := os.ReadFile(filename)
				require.ErrorIs(t, err, os.ErrNotExist)
			}
		})
	}
	t.Run("real HTTP early owner refusal keeps committed response ID", func(t *testing.T) {
		filename := filepath.Join(t.TempDir(), "denial.json")
		type handlerResult struct {
			incomingID string
			canFlush   bool
			writeErr   error
			flushErr   error
		}
		handled := make(chan handlerResult, 1)
		next := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			incomingID := request.Header.Get("X-TokenRouter-Request-ID")
			// Deliberately do not consume Body, matching exhausted native admission.
			w.Header().Set("X-TokenRouter-Request-ID", requestID)
			w.WriteHeader(http.StatusPaymentRequired)
			_, writeErr := io.WriteString(w, rejected)
			_, canFlush := w.(http.Flusher)
			flushErr := http.NewResponseController(w).Flush()
			handled <- handlerResult{incomingID: incomingID, canFlush: canFlush, writeErr: writeErr, flushErr: flushErr}
		})
		server := httptest.NewServer(nativeJoinedObserveDenials(t, next, filename))
		defer server.Close()
		client := server.Client()
		client.Timeout = 5 * time.Second
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(prompt))
		require.NoError(t, err)
		request.Header.Set("Authorization", "Bearer private-credential")
		request.Header.Set("X-TokenRouter-Request-ID", otherID)
		response, err := client.Do(request)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, response.Body.Close()) })
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		select {
		case result := <-handled:
			require.Equal(t, otherID, result.incomingID)
			require.True(t, result.canFlush, "original response writer must preserve http.Flusher")
			require.NoError(t, result.writeErr)
			require.NoError(t, result.flushErr)
		default:
			t.Fatal("original handler did not finish")
		}
		require.Equal(t, http.StatusPaymentRequired, response.StatusCode)
		require.Equal(t, requestID, response.Header.Get("X-TokenRouter-Request-ID"))
		require.Equal(t, rejected, string(body))
		checkWitness(t, filename)
	})
	t.Run("pending unread body cannot delay original response", func(t *testing.T) {
		filename := filepath.Join(t.TempDir(), "denial.json")
		body, sender := io.Pipe()
		t.Cleanup(func() { require.NoError(t, body.Close()) })
		t.Cleanup(func() { require.NoError(t, sender.Close()) })
		request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		request.ContentLength = -1
		request.Body = body
		response := httptest.NewRecorder()
		finished := make(chan struct{})
		type handlerResult struct {
			canFlush bool
			writeErr error
			flushErr error
		}
		handled := make(chan handlerResult, 1)
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-TokenRouter-Request-ID", requestID)
			w.WriteHeader(http.StatusPaymentRequired)
			_, writeErr := io.WriteString(w, rejected)
			_, canFlush := w.(http.Flusher)
			flushErr := http.NewResponseController(w).Flush()
			handled <- handlerResult{canFlush: canFlush, writeErr: writeErr, flushErr: flushErr}
		})
		go func() {
			defer close(finished)
			nativeJoinedObserveDenials(t, next, filename).ServeHTTP(response, request)
		}()
		select {
		case <-finished:
		case <-time.After(time.Second):
			require.NoError(t, sender.Close())
			<-finished
			t.Fatal("denial observer waited for unread request bytes")
		}
		select {
		case result := <-handled:
			require.True(t, result.canFlush, "original response writer must preserve http.Flusher")
			require.NoError(t, result.writeErr)
			require.NoError(t, result.flushErr)
		default:
			t.Fatal("original handler did not finish")
		}
		require.Same(t, body, request.Body)
		require.True(t, response.Flushed)
		require.Equal(t, http.StatusPaymentRequired, response.Code)
		require.Equal(t, rejected, response.Body.String())
		checkWitness(t, filename)
	})
	for _, path := range []string{"GET /v1/chat/completions", "POST /unrelated"} {
		t.Run(path, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "denial.json")
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-TokenRouter-Request-ID", requestID)
				w.WriteHeader(http.StatusPaymentRequired)
				_, err := io.WriteString(w, rejected)
				require.NoError(t, err)
			})
			method, endpoint, ok := strings.Cut(path, " ")
			require.True(t, ok)
			request := httptest.NewRequest(method, endpoint, strings.NewReader(prompt))
			response := httptest.NewRecorder()
			nativeJoinedObserveDenials(t, next, filename).ServeHTTP(response, request)
			require.Equal(t, http.StatusPaymentRequired, response.Code)
			require.Equal(t, rejected, response.Body.String())
			_, err := os.ReadFile(filename)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

// Write accepts every observed byte while retaining one bounded private prefix.
// Truncation affects diagnostics only; every read requested by the handler
// continues through its original reader, preserving reader errors and closing
// through the original request body.
func (capture *nativeJoinedInputCapture) Write(data []byte) (int, error) {
	// Retain only the private prefix so diagnostics cannot grow with the full
	// consumed stream; production admission independently enforces the purchased ceiling.
	capture.read += len(data)
	remaining := min(len(data), nativeJoinedInputCaptureLimit-len(capture.data))
	capture.data = append(capture.data, data[:remaining]...)
	return len(data), nil
}

// nativeJoinedRoot resolves checked-out sources independently of test working
// directory. Both go test and the directly executed compiled fixture use these
// same owner scripts; environment input cannot select an executable or script.
func nativeJoinedRoot(t *testing.T) string {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	require.True(t, ok)
	require.True(t, filepath.IsAbs(source), "qualification requires the actual checked-out source location")
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "..", "..", ".."))
	for _, script := range []string{
		"integrations/payments-host/dist/test/synthetic-host.js",
		"frontend/scripts/test-native-purchase.mjs",
		"desktop-fixture/scripts/e2e/gettok-native-desktop.mts",
	} {
		require.FileExists(t, filepath.Join(root, script))
	}
	return root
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
	group, err := client.Group.Create().SetName("Economy").SetStatus("active").SetRateMultiplier(1).SetAllowedProtocols([]protocol.ProtocolID{protocol.ProtocolOpenAIChatCompletions}).Save(t.Context())
	require.NoError(t, err)
	standard, err := client.Group.Create().SetName("Standard").SetStatus("active").SetRateMultiplier(1).SetAllowedProtocols([]protocol.ProtocolID{protocol.ProtocolOpenAIChatCompletions}).Save(t.Context())
	require.NoError(t, err)
	plan, err := client.SubscriptionPlan.Create().SetName("Native synthetic monthly").SetPrice(10).SetMonthlyLimitUsd(10).SetCurrency("USD").Save(t.Context())
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO subscription_plan_groups(plan_id,group_id,rate_multiplier) VALUES($1,$2,1),($1,$3,1)`, plan.ID, group.ID, standard.ID)
	require.NoError(t, err)
	upstream, err := client.Provider.Create().SetName("Native bounded synthetic route").SetPlatform("openai").SetType("apikey").SetStatus("active").SetSchedulable(true).SetConcurrency(8).SetPriority(1).SetCredentials(map[string]any{
		"api_key": "synthetic-upstream-never-valid", "base_url": "http://127.0.0.1:18423",
		"upstream_protocols": []string{string(protocol.ProtocolOpenAIChatCompletions)},
		"model_mapping":      map[string]any{"gpt-5.1": "gpt-5.1"},
	}).Save(t.Context())
	require.NoError(t, err)
	for _, profile := range []*ent.Group{group, standard} {
		_, err = client.ProviderGroup.Create().SetProviderID(upstream.ID).SetGroupID(profile.ID).Save(t.Context())
		require.NoError(t, err)
	}
	for key, value := range map[string]string{
		"registration_enabled": "false", "email_verify_enabled": "false", "login_agreement_enabled": "false",
		"turnstile_enabled": "false", "tencent_captcha_enabled": "false", "aliyun_captcha_enabled": "false",
		"backend_mode_enabled": "false", "bstats_enabled": "false", "site_name": "Native GetTok qualification",
	} {
		_, err = db.Exec(`INSERT INTO settings(key,value) VALUES($1,$2) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`, key, value)
		require.NoError(t, err)
	}
	return nativeJoinedFixture{Email: user.Email, Password: password, UserID: strconv.FormatInt(user.ID, 10), ModelID: "gpt-5.1", GroupID: strconv.FormatInt(group.ID, 10), Profiles: []nativeJoinedProfile{{GroupID: strconv.FormatInt(group.ID, 10), GroupName: group.Name}, {GroupID: strconv.FormatInt(standard.ID, 10), GroupName: standard.Name}}, MeteredCost: true}, strconv.FormatInt(plan.ID, 10)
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
// The model catalog supplies prices directly because supplements fill gaps and
// cannot override commercial rates already present in the embedded publication.
func nativeJoinedConfig(t *testing.T, db *sql.DB, admin *url.URL, directory string, port int, host nativeJoinedPayment) *config.Config {
	t.Helper()
	redisBinary, err := exec.LookPath("redis-server")
	require.NoError(t, err, "real Redis is required")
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
	require.NoError(t, os.WriteFile(filepath.Join(directory, "models_dev_catalog_v2.json"), []byte(nativeJoinedModelCatalog), 0o400))
	var secrets [96]byte
	_, err = rand.Read(secrets[:])
	require.NoError(t, err)
	settings := map[string]any{
		"config_version": 2, "timezone": "UTC",
		"server":          map[string]any{"host": "127.0.0.1", "port": port, "mode": "release"},
		"database":        map[string]any{"host": "127.0.0.1", "port": databasePort, "user": admin.User.Username(), "password": password, "dbname": databaseName, "sslmode": "disable", "max_open_conns": 24, "max_idle_conns": 2},
		"redis":           map[string]any{"host": "127.0.0.1", "port": redisPort, "pool_size": 16, "min_idle_conns": 0},
		"model_catalog":   map[string]any{"catalog_url": "", "supplement_file": ""},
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

// nativeJoinedPriceResolver loads the same configured catalog as the application.
// The fixture has no group price cards; ordinary catalog resolution therefore
// supplies the effective tariff without starting a refresh loop or spending funds.
func nativeJoinedPriceResolver(t *testing.T, cfg *config.Config) *billing.PriceResolver {
	t.Helper()
	require.Empty(t, cfg.ModelCatalog.CatalogURL, "synthetic qualification must retain its local catalog")
	catalog, err := provideModelCatalogService(cfg, nil)
	require.NoError(t, err)
	require.NoError(t, catalog.Initialize())
	t.Cleanup(catalog.Stop)
	require.Empty(t, catalog.AttributesSnapshot().LastError, "catalog fallback must not hide an invalid fixture source")
	calculator := billing.NewCalculator(catalog, billing.CalculatorOptions{})
	return billing.NewPriceResolver(nil, calculator, nil, nil)
}

// nativeJoinedPaidTariff checks the original paid terms before Desktop launches.
// The snapshot comes from the SDK-created purchase and grant, so this check
// cannot replace purchased limits or consume an admission while diagnosing prices.
// Both named profiles must retain exactly the purchased group set and unit rates.
// Reusing the production resolver for each group preserves the existing synthetic
// cost witnesses while the Desktop journey changes which exact group it binds.
func nativeJoinedPaidTariff(t *testing.T, cfg *config.Config, fixture nativeJoinedFixture, paidIdentity string) {
	t.Helper()
	var paid struct {
		Terms billing.NativePaidTerms `json:"terms"` // original evidence-issued paid terms
	}
	require.NoError(t, json.Unmarshal([]byte(paidIdentity), &paid))
	require.NoError(t, paid.Terms.Validate())
	require.GreaterOrEqual(t, paid.Terms.MaxAccepted, 8, "accepted-request capacity must not mask paid-period exhaustion")
	require.Len(t, fixture.Profiles, 2)
	require.Equal(t, fixture.GroupID, fixture.Profiles[0].GroupID)
	require.Contains(t, paid.Terms.Models, fixture.ModelID)
	resolver := nativeJoinedPriceResolver(t, cfg)
	var groups []int64
	rates := make(map[int64]float64)
	for _, profile := range fixture.Profiles {
		groupID, err := strconv.ParseInt(profile.GroupID, 10, 64)
		require.NoError(t, err)
		groups = append(groups, groupID)
		rates[groupID] = 1
		resolved := resolver.Resolve(t.Context(), billing.PricingInput{Model: fixture.ModelID, GroupID: &groupID})
		nativeJoinedAssertTariff(t, resolved, paid.Terms, groupID)
	}
	require.ElementsMatch(t, groups, paid.Terms.GroupIDs)
	require.Equal(t, rates, paid.Terms.GroupRates)
	t.Log(`{"nativeSyntheticTariff":"passed","catalog":"local-v2","terms":"original-paid-grant"}`)
}

// nativeJoinedAssertTariff checks admission exposure and the joined cost witnesses.
// Explicit zero output and cache prices must survive catalog conversion. The
// production cost calculator supplies both the purchased ceiling and the measured
// amounts; this assertion does not create a parallel pricing implementation.
func nativeJoinedAssertTariff(t *testing.T, resolved *billing.ResolvedPricing, terms billing.NativePaidTerms, groupID int64) {
	t.Helper()
	require.Equal(t, billing.PricingSourceCatalog, resolved.Source)
	require.NotNil(t, resolved.BasePricing)
	base := resolved.BasePricing
	require.Equal(t, 0.001, base.InputPricePerToken)
	require.Zero(t, base.OutputPricePerToken)
	require.Zero(t, base.CacheReadPricePerToken)
	require.Zero(t, base.CacheCreationPricePerToken)
	require.True(t, base.CacheCreationPriceExplicit)
	require.Empty(t, base.ServiceTierPrices)
	require.Empty(t, base.ContextPrices)
	maximum, err := billing.NativeTextCostUpperBound(resolved, terms, groupID)
	require.NoError(t, err)
	require.LessOrEqual(t, maximum, terms.MaxRequestCostUSD)
	require.Equal(t, 1.0, terms.GroupRates[groupID])
	for tokens, expected := range map[int]float64{3000: 3, 5000: 5, 10000: 10} {
		cost, err := pricing.CalculateCost(resolved, pricing.CostInput{
			Model: "gpt-5.1", Tokens: pricing.UsageTokens{InputTokens: tokens, OutputTokens: 1, CacheReadTokens: 1, CacheCreationTokens: 1},
			RateMultiplier: terms.GroupRates[groupID], ReasoningEffort: "medium",
		})
		require.NoError(t, err)
		require.Equal(t, expected, cost.TotalCost)
		require.Equal(t, expected, cost.ActualCost)
	}
}

// nativeJoinedPort picks a loopback port whose digits cannot turn the plan link
// in an exhausted-allowance refusal into one OpenCode retries as a server error.
// Production origins carry no port; this keeps the fixture just as terminal.
func nativeJoinedPort(t *testing.T) int {
	t.Helper()
	for {
		port := freeServerPort(t)
		if !gatewayhttp.TriggersClientRetry(strconv.Itoa(port)) {
			return port
		}
	}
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
// CI, PNPM_HOME and the explicit package-manager launch guard retain the verified
// package graph across both child hops without copying authentication state.
func nativeJoinedDesktopEnv(fixture string) []string {
	values := []string{"GETTOK_NATIVE_E2E_FIXTURE=" + fixture}
	for _, key := range []string{
		"CI",
		"PNPM_HOME",
		"pnpm_config_verify_deps_before_run",
		"DISPLAY",
		"XAUTHORITY",
		"DBUS_SESSION_BUS_ADDRESS",
		"XDG_CURRENT_DESKTOP",
		"DESKTOP_SESSION",
		"XDG_RUNTIME_DIR",
		"GETTOK_NATIVE_E2E_PNPM",
		"GETTOK_NATIVE_E2E_PLAYWRIGHT",
		"ELECTRON_OVERRIDE_DIST_PATH",
		"GETTOK_NATIVE_E2E_BROWSER",
		"GETTOK_NATIVE_E2E_TMP",
	} {
		if value := os.Getenv(key); value != "" {
			values = append(values, key+"="+value)
		}
	}
	return values
}

// nativeJoinedPaidIdentity reads immutable purchase and grant identity before
// Desktop starts. Comparing this exact snapshot afterward detects replacement
// orders, intervals, funding or terms without reading private SDK storage.
func nativeJoinedPaidIdentity(t *testing.T, db *sql.DB, fixture nativeJoinedFixture) string {
	t.Helper()
	var snapshot string
	require.NoError(t, db.QueryRow(`SELECT jsonb_build_object(
'purchase',p.id,'sdkIntent',p.sdk_intent_id,'order',p.order_id,'cycle',c.id,
'cycleOrder',c.order_id,'transaction',c.transaction_ref,'providerSubscription',c.provider_subscription_ref,
'financialScope',c.financial_scope,'cycleStartsAt',c.starts_at,'cycleEndsAt',c.ends_at,
'grant',s.id,'payer',p.user_id,'startsAt',s.starts_at,'expiresAt',s.expires_at,
'allowanceUsd',s.monthly_limit_usd,'windowStart',s.monthly_window_start,
'fundingPolicy',s.funding_policy,'terms',s.paid_terms)::text
FROM gettok_native_purchases p JOIN gettok_native_paid_cycles c ON c.purchase_id=p.id
JOIN user_subscriptions s ON s.id=c.grant_id AND s.native_paid_cycle_id=c.id
WHERE p.user_id=$1 AND s.user_id=$1 AND s.id=$2 AND p.sdk_intent_id IS NOT NULL`, fixture.UserID, fixture.SubscriptionID).Scan(&snapshot))
	return snapshot
}

// nativeJoinedFinancialWitness observes original paid custody after actual work.
// The positive wallet remains unchanged while distinct recipient keys consume
// exactly the purchased allowance. Exhaustion creates no new purchase or paid
// cycle. A canceled dispatched request may retain uncertain admission custody;
// final withdrawal denies every app grant without erasing that responsibility.
// Both authorized groups must have positive settled work on this same grant;
// every admission outside their exact set or original paid period remains a failure.
func nativeJoinedFinancialWitness(t *testing.T, db *sql.DB, fixture nativeJoinedFixture, paidIdentity string) {
	t.Helper()
	require.Len(t, fixture.Profiles, 2)
	require.Equal(t, fixture.GroupID, fixture.Profiles[0].GroupID)
	require.NotEqual(t, fixture.GroupID, fixture.Profiles[1].GroupID)
	require.Equal(t, paidIdentity, nativeJoinedPaidIdentity(t, db, fixture), "inference and exhaustion retain original paid identity and terms")
	var balance, usage, actual, covered, operator string
	require.NoError(t, db.QueryRow(`SELECT balance::text FROM users WHERE id=$1`, fixture.UserID).Scan(&balance))
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd::text FROM user_subscriptions WHERE id=$1 AND user_id=$2`, fixture.SubscriptionID, fixture.UserID).Scan(&usage))
	require.NoError(t, db.QueryRow(`SELECT COALESCE(SUM(actual_cost_usd),0)::text,COALESCE(SUM(customer_covered_usd),0)::text,COALESCE(SUM(operator_covered_usd),0)::text FROM gettok_native_admissions WHERE user_id=$1 AND grant_id=$2 AND state='settled'`, fixture.UserID, fixture.SubscriptionID).Scan(&actual, &covered, &operator))
	for _, item := range []struct {
		value string
		want  float64
	}{{balance, 100}, {usage, 10}, {actual, 10}, {covered, 10}, {operator, 0}} {
		number, err := strconv.ParseFloat(item.value, 64)
		require.NoError(t, err)
		require.Equal(t, item.want, number)
	}
	// The shared allowance total alone cannot establish that each selected paid
	// profile was charged the intended amount by its own recipient key.
	for _, profile := range fixture.Profiles {
		var groupActual string
		var groupKeys int
		require.NoError(t, db.QueryRow(`SELECT
			COALESCE(SUM(actual_cost_usd),0)::text,
			count(DISTINCT api_key_id) FILTER (WHERE actual_cost_usd>0)
			FROM gettok_native_admissions
			WHERE user_id=$1 AND grant_id=$2 AND group_id=$3 AND state='settled'`,
			fixture.UserID, fixture.SubscriptionID, profile.GroupID).Scan(&groupActual, &groupKeys))
		cost, err := strconv.ParseFloat(groupActual, 64)
		require.NoError(t, err)
		require.Equal(t, 5.0, cost, "settled cost for paid group %s", profile.GroupName)
		require.Equal(t, 1, groupKeys, "charged keys for paid group %s", profile.GroupName)
	}
	var applied, active int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM gettok_native_payment_receipts WHERE disposition='applied'`).Scan(&applied))
	require.Positive(t, applied)
	var purchases, orders, cycles, grants, transactions, keys, groups, foreign int
	require.NoError(t, db.QueryRow(`SELECT
(SELECT count(*) FROM gettok_native_purchases WHERE user_id=$1),
(SELECT count(*) FROM payment_orders WHERE user_id=$1),
(SELECT count(*) FROM gettok_native_paid_cycles c JOIN gettok_native_purchases p ON p.id=c.purchase_id WHERE p.user_id=$1),
(SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL),
(SELECT count(DISTINCT r.aggregate_id) FROM gettok_native_payment_receipts r JOIN gettok_native_purchases p ON p.request_key=r.purchase_key WHERE p.user_id=$1 AND r.aggregate_type='transaction'),
(SELECT count(DISTINCT api_key_id) FROM gettok_native_admissions WHERE user_id=$1 AND grant_id=$2 AND state='settled' AND actual_cost_usd>0),
(SELECT count(DISTINCT group_id) FROM gettok_native_admissions WHERE user_id=$1 AND grant_id=$2 AND state='settled' AND actual_cost_usd>0),
(SELECT count(*) FROM gettok_native_admissions WHERE user_id=$1 AND
(grant_id<>$2 OR group_id NOT IN ($3,$4) OR cycle_id<>(SELECT native_paid_cycle_id FROM user_subscriptions WHERE id=$2 AND user_id=$1)))`, fixture.UserID, fixture.SubscriptionID, fixture.GroupID, fixture.Profiles[1].GroupID).Scan(&purchases, &orders, &cycles, &grants, &transactions, &keys, &groups, &foreign))
	for _, item := range []struct {
		name string
		got  int
		want int
	}{
		{"purchase", purchases, 1},
		{"payment order", orders, 1},
		{"paid cycle", cycles, 1},
		{"paid grant", grants, 1},
		{"provider transaction", transactions, 1},
		{"measured recipient keys", keys, 2},
		{"measured native profiles", groups, 2},
		{"foreign period or group admissions", foreign, 0},
	} {
		require.Equal(t, item.want, item.got, item.name)
	}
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

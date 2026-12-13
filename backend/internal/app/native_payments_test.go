package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/modelcatalog/provider"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_payments_test.go checks the reviewed merchant 47300 sandbox offer
// example through the production catalog loader, catalog validation, output
// bound and exposure guard. The request shape comes from the joined Desktop
// OpenCode evidence; the tariff is the qualified route assumption below, not a
// statement about any live provider price.

const (
	// nativeOfferV2Catalog is the reviewed example catalog. Its plan and group IDs
	// are placeholders that each deployment replaces with its own records.
	nativeOfferV2Catalog = "../../../deploy/native-payments/paddle-sandbox-47300-v2.catalog.example.json"

	// nativeOfferV2HostOffers is the matching payment host offer revision.
	nativeOfferV2HostOffers = "../../../deploy/native-payments/paddle-sandbox-47300-v2.host-offers.example.json"

	// nativeDesktopLargestRequestBytes is the largest Desktop OpenCode request
	// observed in the joined journey artifact of run 48420981455.
	nativeDesktopLargestRequestBytes = 149812

	// The output caps Desktop OpenCode sent in that journey. GetTok's provider
	// configuration declared no output limit for the model.
	nativeDesktopSmallOutputCap, nativeDesktopDefaultOutputCap = 8192, 32000

	// nativeOfferV2Tariff fixes gpt-4o-mini at USD 0.15 input, 0.075 cache read
	// and 0.60 output per million tokens with no cache-write or service-tier
	// price. A qualified route must supply such a fixed tariff.
	nativeOfferV2Tariff = `{
  "openai": {
    "id": "openai",
    "models": {
      "gpt-4o-mini": {
        "id": "gpt-4o-mini", "type": "chat", "name": "Qualified gpt-4o-mini",
        "capabilities": {"tools": {"supported": true}},
        "modalities": {"input": ["text"], "output": ["text"]},
        "limit": {"context": 128000, "input": 128000, "output": 16384},
        "cost": {"text": {
          "input": {"price": 0.15, "cache": {"read": 0.075, "write": 0}},
          "output": {"price": 0.6}
        }}
      }
    }
  }
}`
)

// nativeCatalogOnlyStore satisfies catalog validation without a database.
// NewNativeRecurring validates offers before any repository method is used.
type nativeCatalogOnlyStore struct {
	payment.NativePurchaseRepository // Nil delegate; validation never calls it.
}

// TestReadNativePaymentCatalogPaddleSandboxOfferV2 loads the example through the
// production loader and the payment catalog validator. The terms must admit the
// request size Desktop OpenCode sent in the joined journey, and the host offer
// must be the same immutable revision as the native catalog.
func TestReadNativePaymentCatalogPaddleSandboxOfferV2(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeOfferV2Catalog)
	require.NoError(t, err)
	require.Len(t, offers, 1)
	offer := offers[0]
	scope := payment.NativePaymentScope{ApplicationID: "gettok", Provider: "paddle", PaymentAccountID: "47300", Environment: "sandbox"}
	// Every offer is validated before checkout enablement, which needs a live host.
	_, err = payment.NewNativeRecurring(payment.NativePaymentConnection{Store: nativeCatalogOnlyStore{}, Scope: scope, Offers: offers})
	require.NoError(t, err)
	require.Equal(t, "2", offer.Offer.Version)
	require.Equal(t, "2000", offer.ExpectedMinorUnits)
	require.Equal(t, 20.0, offer.AllowanceUSD)
	require.Equal(t, []string{"gpt-4o-mini"}, offer.Terms.Models)
	require.GreaterOrEqual(t, offer.Terms.MaxInputBytes, nativeDesktopLargestRequestBytes)

	contents, err := os.ReadFile(nativeOfferV2HostOffers)
	require.NoError(t, err)
	var hostOffers []payment.NativeOffer
	require.NoError(t, json.Unmarshal(contents, &hostOffers))
	require.Equal(t, []payment.NativeOffer{offer.Offer}, hostOffers)
}

// TestReadNativePaymentCatalogPlanRank loads a ranked copy of the example through the strict
// production loader. The loader rejects unknown fields, so it must accept planRank inside the
// offer, and catalog validation must refuse a rank the Payments SDK would treat as invalid.
func TestReadNativePaymentCatalogPlanRank(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeOfferV2Catalog)
	require.NoError(t, err)
	scope := payment.NativePaymentScope{ApplicationID: "gettok", Provider: "paddle", PaymentAccountID: "47300", Environment: "sandbox"}
	for _, test := range []struct {
		rank  int64 // Plan rank written into the catalog file.
		valid bool  // Whether catalog validation admits it.
	}{{rank: 0, valid: true}, {rank: 3, valid: true}, {rank: -1, valid: false}} {
		ranked := offers[0]
		ranked.Offer.PlanRank = &test.rank
		contents, err := json.Marshal([]payment.NativeCatalogOffer{ranked})
		require.NoError(t, err)
		path := filepath.Join(t.TempDir(), "catalog.json")
		require.NoError(t, os.WriteFile(path, contents, 0o600))
		loaded, err := readNativePaymentCatalog(path)
		require.NoError(t, err)
		require.Equal(t, test.rank, *loaded[0].Offer.PlanRank)
		_, err = payment.NewNativeRecurring(payment.NativePaymentConnection{Store: nativeCatalogOnlyStore{}, Scope: scope, Offers: loaded})
		if test.valid {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, payment.ErrNativePurchaseConflict)
		}
	}
}

// TestValidateNativeOfferOutputLimits checks purchasable offers against the
// embedded model catalog the startup hook reads. The reviewed example fits the
// gpt-4o-mini output limit; a larger maximum, an unknown model and a model
// catalog that did not load all refuse startup with checkout enabled.
func TestValidateNativeOfferOutputLimits(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeOfferV2Catalog)
	require.NoError(t, err)
	embedded := &config.Config{}
	embedded.Storage.Dir = t.TempDir()
	catalog := nativeOfferV2ModelCatalog(t, embedded)
	limit := catalog.ModelAttributes("gpt-4o-mini").OutputLimit
	require.NotNil(t, limit)
	require.Equal(t, *limit, offers[0].Terms.MaxOutputTokens)
	require.NoError(t, validateNativeOfferOutputLimits(offers, catalog))

	oversized := offers[0]
	oversized.Terms.MaxOutputTokens = nativeDesktopDefaultOutputCap
	require.ErrorContains(t, validateNativeOfferOutputLimits([]payment.NativeCatalogOffer{oversized}, catalog), "exceeds the gpt-4o-mini output limit 16384")

	unknown := offers[0]
	unknown.Terms.Models = []string{"gpt-4o-mini", "native-test-unlisted-model"}
	require.ErrorContains(t, validateNativeOfferOutputLimits([]payment.NativeCatalogOffer{unknown}, catalog), "has no catalog output limit")
	require.ErrorContains(t, validateNativeOfferOutputLimits(offers, nil), "has no catalog output limit")
	require.NoError(t, validateNativeOfferOutputLimits(nil, nil), "disabled checkout has no purchasable offers")
}

// TestProvideNativePaymentsRegistersOutputLimitCheck builds the enabled
// composition and starts its lifecycle, so removing the hook registration fails
// here. With checkout enabled an oversized offer stops startup and the reviewed
// example starts; with checkout disabled the oversized offer is not checked. Plan
// changes stay off in every case, and each startup that succeeds starts the
// proration credit sweep anyway: a credit that began waiting before the switch was
// turned off keeps its deadline.
func TestProvideNativePaymentsRegistersOutputLimitCheck(t *testing.T) {
	t.Setenv("NATIVE_TEST_SERVICE_SECRET", strings.Repeat("s", 32))
	t.Setenv("NATIVE_TEST_CALLBACK_SECRET", strings.Repeat("c", 32))
	// The composition keeps the pool handle; no case opens a connection.
	db, err := sql.Open("postgres", "postgres://native@127.0.0.1:1/unused?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	contents, err := os.ReadFile(nativeOfferV2Catalog)
	require.NoError(t, err)
	oversized := filepath.Join(t.TempDir(), "oversized.catalog.json")
	require.NoError(t, os.WriteFile(oversized, []byte(strings.Replace(string(contents), `"maxOutputTokens": 16384`, `"maxOutputTokens": 32000`, 1)), 0o400))
	embedded := &config.Config{}
	embedded.Storage.Dir = t.TempDir()
	models := nativeOfferV2ModelCatalog(t, embedded)

	for _, tc := range []struct {
		catalog  string
		checkout bool
		failure  string
	}{
		{catalog: oversized, checkout: true, failure: "exceeds the gpt-4o-mini output limit 16384"},
		{catalog: nativeOfferV2Catalog, checkout: true},
		{catalog: oversized, checkout: false},
	} {
		cfg := &config.Config{}
		cfg.NativePayments = config.NativePaymentsConfig{
			Enabled: true, CheckoutEnabled: tc.checkout, HostURL: "http://127.0.0.1:1",
			ApplicationID: "gettok", PaymentAccountID: "47300", Environment: "sandbox", ProducerNamespace: "native-test",
			ServiceSecretEnv: "NATIVE_TEST_SERVICE_SECRET", CallbackSecretEnv: "NATIVE_TEST_CALLBACK_SECRET",
			CatalogFile: tc.catalog, QualificationProfile: "paddle_sandbox_evaluation_47300_v1",
		}
		var started []string
		manager := lifecycle.New(func(name, event string, _ error) {
			if event == "started" {
				started = append(started, name)
			}
		})
		runtime, err := provideNativePayments(cfg, db, models, nil, manager)
		require.NoError(t, err)
		require.NotNil(t, runtime.Service)
		require.False(t, cfg.NativePayments.PlanChanges)
		err = manager.Start(t.Context())
		if tc.failure == "" {
			require.NoError(t, err, "catalog %s checkout %v", tc.catalog, tc.checkout)
			require.Contains(t, started, "NativePlanChangeCreditSweep", "catalog %s checkout %v", tc.catalog, tc.checkout)
		} else {
			require.ErrorContains(t, err, tc.failure)
		}
	}
}

// TestProvideNativePaymentsChecksLiveTariff builds the live production
// composition with placeholder plan rows and group, then starts its lifecycle.
// The shipped DeepInfra tariff starts; a group price card over it stops startup
// with checkout open, and closing checkout skips the check, so removing the
// tariff step from the startup hook fails here.
func TestProvideNativePaymentsChecksLiveTariff(t *testing.T) {
	t.Setenv("NATIVE_TEST_SERVICE_SECRET", strings.Repeat("s", 32))
	t.Setenv("NATIVE_TEST_CALLBACK_SECRET", strings.Repeat("c", 32))
	// The composition keeps the pool handle; no case opens a connection.
	db, err := sql.Open("postgres", "postgres://native@127.0.0.1:1/unused?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	contents, err := os.ReadFile(nativeLiveCatalog)
	require.NoError(t, err)
	bound := strings.ReplaceAll(string(contents), `"groupIds": []`, `"groupIds": [1]`)
	for plan := 1; strings.Contains(bound, `"planId": 0,`); plan++ {
		bound = strings.Replace(bound, `"planId": 0,`, `"planId": `+strconv.Itoa(plan)+`,`, 1)
	}
	catalogFile := filepath.Join(t.TempDir(), "live.catalog.json")
	require.NoError(t, os.WriteFile(catalogFile, []byte(bound), 0o400))
	tariff := &config.Config{}
	tariff.Storage.Dir = t.TempDir()
	tariff.ModelCatalog.SupplementFile = nativeLiveTariff
	models, err := provideModelCatalogService(tariff, nil)
	require.NoError(t, err)
	require.NoError(t, models.Initialize())
	t.Cleanup(models.Stop)
	calculator := billing.NewCalculator(models, billing.CalculatorOptions{})

	for _, tc := range []struct {
		name     string
		prices   *billing.PriceResolver
		checkout bool
		failure  string
	}{
		{name: "shipped tariff", prices: billing.NewPriceResolver(nil, calculator, nil, nil), checkout: true},
		{name: "group card", prices: billing.NewPriceResolver(nativeGroupCard{groupID: 1}, calculator, nil, nil), checkout: true, failure: "not the pinned local tariff"},
		{name: "closed checkout", prices: billing.NewPriceResolver(nativeGroupCard{groupID: 1}, calculator, nil, nil)},
	} {
		cfg := &config.Config{}
		cfg.NativePayments = config.NativePaymentsConfig{
			Enabled: true, CheckoutEnabled: tc.checkout, HostURL: "http://127.0.0.1:1",
			ApplicationID: "gettok", PaymentAccountID: "285500", Environment: "production", ProducerNamespace: "native-live-test",
			ServiceSecretEnv: "NATIVE_TEST_SERVICE_SECRET", CallbackSecretEnv: "NATIVE_TEST_CALLBACK_SECRET",
			CatalogFile: catalogFile, QualificationProfile: config.PaddleProductionProfile,
		}
		manager := lifecycle.New()
		runtime, err := provideNativePayments(cfg, db, models, tc.prices, manager)
		require.NoError(t, err, tc.name)
		require.NotNil(t, runtime.Service, tc.name)
		err = manager.Start(t.Context())
		if tc.failure == "" {
			require.NoError(t, err, tc.name)
		} else {
			require.ErrorContains(t, err, tc.failure, tc.name)
		}
	}
}

// TestBoundNativeChatPaddleSandboxOfferV2 sends Desktop-sized output caps through
// the admission normalizer. Version 2 keeps the observed 8,192 cap and the model
// maximum, while the earlier 1,024-token limit refuses them instead of lowering
// them. The 32,000 cap stays refused on gpt-4o-mini until Desktop sends at most
// the model output limit.
func TestBoundNativeChatPaddleSandboxOfferV2(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeOfferV2Catalog)
	require.NoError(t, err)
	maximum := offers[0].Terms.MaxOutputTokens
	for _, requested := range []int{nativeDesktopSmallOutputCap, maximum, nativeDesktopDefaultOutputCap} {
		for _, field := range []string{"max_tokens", "max_completion_tokens"} {
			request, err := json.Marshal(map[string]any{
				"model":    "gpt-4o-mini",
				"messages": []map[string]string{{"role": "user", "content": "Summarize the task board."}},
				field:      requested,
				"stream":   true,
				"tools":    []map[string]any{{"type": "function", "function": map[string]any{"name": "read", "parameters": map[string]any{"type": "object"}}}},
			})
			require.NoError(t, err)
			_, model, bound, err := boundNativeChat(request, maximum)
			if requested > maximum {
				require.True(t, errors.Is(err, billing.ErrNativeAdmissionInvalid), "%s=%d must exceed the version 2 limit", field, requested)
				continue
			}
			require.NoError(t, err, "%s=%d", field, requested)
			require.Equal(t, "gpt-4o-mini", model)
			require.Equal(t, requested, bound)
			_, _, _, err = boundNativeChat(request, 1024)
			require.True(t, errors.Is(err, billing.ErrNativeAdmissionInvalid), "%s=%d must exceed the version 1 limit", field, requested)
		}
	}
}

// TestNativeTextCostUpperBoundPaddleSandboxOfferV2 checks the purchased request
// ceiling with the production price resolver. A fixed qualified tariff keeps the
// worst case within the ceiling, while the embedded commercial entry carries a
// priority service-tier multiplier and therefore fails closed.
func TestNativeTextCostUpperBoundPaddleSandboxOfferV2(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeOfferV2Catalog)
	require.NoError(t, err)
	terms := offers[0].Terms
	groupID := terms.GroupIDs[0]

	qualified := &config.Config{}
	qualified.Storage.Dir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(qualified.Storage.Dir, "models_dev_catalog_v2.json"), []byte(nativeOfferV2Tariff), 0o400))
	resolved := nativeOfferV2Resolver(t, qualified).Resolve(t.Context(), billing.PricingInput{Model: "gpt-4o-mini", GroupID: &groupID})
	maximum, err := billing.NativeTextCostUpperBound(resolved, terms, groupID)
	require.NoError(t, err)
	// 262,144 input tokens at 0.15 plus 16,384 output tokens at 0.60 per million.
	require.InDelta(t, 0.049152, maximum, 1e-9)
	require.LessOrEqual(t, maximum, terms.MaxRequestCostUSD)

	embedded := &config.Config{}
	embedded.Storage.Dir = t.TempDir()
	resolved = nativeOfferV2Resolver(t, embedded).Resolve(t.Context(), billing.PricingInput{Model: "gpt-4o-mini", GroupID: &groupID})
	_, err = billing.NativeTextCostUpperBound(resolved, terms, groupID)
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
}

// nativeOfferV2Resolver returns the ordinary price resolver over the
// configured model catalog.
func nativeOfferV2Resolver(t *testing.T, cfg *config.Config) *billing.PriceResolver {
	t.Helper()
	catalog := nativeOfferV2ModelCatalog(t, cfg)
	return billing.NewPriceResolver(nil, billing.NewCalculator(catalog, billing.CalculatorOptions{}), nil, nil)
}

// nativeOfferV2ModelCatalog loads the configured model catalog without a remote
// source or refresh loop.
func nativeOfferV2ModelCatalog(t *testing.T, cfg *config.Config) *provider.Service {
	t.Helper()
	catalog, err := provideModelCatalogService(cfg, nil)
	require.NoError(t, err)
	require.NoError(t, catalog.Initialize())
	t.Cleanup(catalog.Stop)
	require.Empty(t, catalog.AttributesSnapshot().LastError)
	return catalog
}

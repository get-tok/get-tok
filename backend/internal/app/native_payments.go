package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/config"
	gatewayhttp "github.com/TokenFlux/TokenRouter/internal/gateway/httpapi"
	"github.com/TokenFlux/TokenRouter/internal/modelcatalog"
	"github.com/TokenFlux/TokenRouter/internal/modelcatalog/provider"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	paymenthttp "github.com/TokenFlux/TokenRouter/internal/payment/httpapi"
	"github.com/TokenFlux/TokenRouter/internal/payment/nativehost"
	paymentpostgres "github.com/TokenFlux/TokenRouter/internal/payment/postgres"
)

// nativeOfferChecksStartOrder runs right after ModelCatalogInitialization (188),
// which loads the output limits and prices, and before the HTTP server is served.
const nativeOfferChecksStartOrder = 189

// native_payments.go composes the optional native recurring payment profile from
// its existing database and one private SDK host. Disabled configuration opens
// no additional routes or workers. Enabled configuration reads separate command
// and callback credential references while the provider credential remains solely
// with the independently deployed TypeScript payment host.
//
// The catalog is a bounded server-owned file of immutable offer revisions and
// native allowance terms. Each purchase snapshots it before dispatch, and old
// orders remain recoverable after current catalog changes. The native store owns
// receipts and paid grants in one SQL transaction; the browser service and evidence
// handler receive only their required operations and no SDK administration authority.

// nativePaymentsRuntime exposes the optional native use cases and local evidence custody owner.
type nativePaymentsRuntime struct {
	Service *payment.NativeRecurring           // Native recurring intention coordinator.
	Store   *paymentpostgres.NativeStore       // Native receipt and grant owner.
	Handler *paymenthttp.NativePaymentsHandler // Browser and private callback boundary.
}

// nativeModelLimits reads loaded model metadata for offer qualification.
type nativeModelLimits interface {
	ModelAttributes(model string) modelcatalog.Attributes
}

// provideNativePayments validates enabled deployment inputs before mounting any payment route.
// The existing database owner retains its pool lifetime. Catalog and credentials
// are copied at construction; no order, provider mutation or native allowance is
// created during application assembly, and new collection requires its separate flag.
//
// The model catalog loads in a lifecycle hook, so purchasable offers are checked
// against model output limits, and live offers against their pinned tariff, in
// the next startup hook rather than here.
func provideNativePayments(cfg *config.Config, db *sql.DB, models *provider.Service, prices *billing.PriceResolver, manager *lifecycle.Manager) (*nativePaymentsRuntime, error) {
	result := &nativePaymentsRuntime{}
	settings := cfg.NativePayments
	if !settings.Enabled {
		return result, nil
	}
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	// Upgrade charges grant on the plan change switch alone, so closing checkout
	// does not hold upgrades the payment host already charged.
	var primaryOptions []paymentpostgres.NativeStoreOption
	if settings.PlanChanges {
		primaryOptions = append(primaryOptions, paymentpostgres.WithPlanChanges())
	}
	primary, store, secret, err := nativePaymentConnection(settings, db, "paddle", "monthly", primaryOptions...)
	if err != nil {
		return nil, err
	}
	var additional []payment.NativePaymentConnection
	var manualRoutes []paymenthttp.NativeEvidenceRoute
	if settings.Manual.Enabled {
		options := []paymentpostgres.NativeStoreOption{paymentpostgres.WithTransferPolicy(manualTransferPolicy(settings.Manual.QualificationProfile))}
		if settings.Manual.SimulatedSandboxCollection {
			options = append(options, paymentpostgres.WithSimulatedSandboxCollection())
		}
		manual, manualStore, manualSecret, err := nativePaymentConnection(settings.ManualSettings(), db, "nowpayments", "one_time", options...)
		if err != nil {
			return nil, err
		}
		if manualSecret == secret || manualSecret == os.Getenv(settings.ServiceSecretEnv) ||
			os.Getenv(settings.Manual.ServiceSecretEnv) == secret || os.Getenv(settings.Manual.ServiceSecretEnv) == os.Getenv(settings.ServiceSecretEnv) {
			return nil, errors.New("native payment scopes require distinct credentials")
		}
		additional = append(additional, manual)
		manualRoutes = append(manualRoutes, paymenthttp.NativeEvidenceRoute{Receiver: manualStore, Secret: manualSecret})
	}
	service, err := payment.NewNativeRecurring(primary, additional...)
	if err != nil {
		return nil, err
	}
	if offers, enabled := service.Offers(); enabled {
		if err := validateNativeOfferNames(offers); err != nil {
			return nil, err
		}
		var limits nativeModelLimits
		if models != nil {
			limits = models
		}
		pinned := settings.PinsLocalTariff()
		manager.Register(lifecycle.Hook{Name: "NativeOfferChecks", StartOrder: nativeOfferChecksStartOrder, Start: func(ctx context.Context) error {
			if err := validateNativeOfferOutputLimits(offers, limits); err != nil {
				return err
			}
			if !pinned {
				return nil
			}
			return validateNativeOfferTariffs(ctx, offers, prices)
		}})
	}
	result.Service, result.Store = service, store
	result.Handler = paymenthttp.NewNativePaymentsHandler(service, store, secret, manualRoutes...)
	if settings.Manual.Enabled {
		// Only the one-time scope depends on provider notifications that can be lost for good.
		registerNativePaymentRefresh(manager, service)
	}
	// A credit wait started while plan changes were on keeps its deadline after the
	// switch is turned off, so the sweep runs either way.
	registerNativeCreditSweep(manager, store)
	return result, nil
}

// validateNativeOfferOutputLimits refuses purchasable offers whose output
// maximum exceeds a model's catalog output limit. Admission keeps a client cap
// up to the purchased maximum, so a larger maximum would sell requests the
// upstream rejects or a provider rule strips; dispatch then refuses the changed
// request. A model without a known limit fails closed, including when the model
// catalog did not load. Disabled checkout skips this check, so evidence custody
// and recovery of retained purchases do not depend on today's model metadata.
func validateNativeOfferOutputLimits(offers []payment.NativeCatalogOffer, models nativeModelLimits) error {
	for _, offer := range offers {
		for _, model := range offer.Terms.Models {
			var limit *int
			if models != nil {
				limit = models.ModelAttributes(model).OutputLimit
			}
			if limit == nil || *limit <= 0 {
				return fmt.Errorf("native offer %s: model %s has no catalog output limit", offer.Offer.OfferID, model)
			}
			if offer.Terms.MaxOutputTokens > *limit {
				return fmt.Errorf("native offer %s: maxOutputTokens %d exceeds the %s output limit %d", offer.Offer.OfferID, offer.Terms.MaxOutputTokens, model, *limit)
			}
		}
	}
	return nil
}

// validateNativeOfferTariffs runs the pinned admission price check for every
// model in every purchased group of the live offers. Admission repeats it per
// request, so a later catalog refresh refuses paid work for the affected model
// instead of changing its cost; this check keeps a deployment from opening
// checkout when the tariff is already lost or a group card overrides it. Like the
// output limits it runs only with checkout open, so closing checkout lets GetTok
// start and keep serving retained grants on the models that kept their tariff.
func validateNativeOfferTariffs(ctx context.Context, offers []payment.NativeCatalogOffer, prices *billing.PriceResolver) error {
	for _, offer := range offers {
		for _, groupID := range offer.Terms.GroupIDs {
			for _, model := range offer.Terms.Models {
				if err := checkNativeTariff(ctx, prices, offer.Terms, groupID, model, true); err != nil {
					return fmt.Errorf("native offer %s: model %s in group %d: %w", offer.Offer.OfferID, model, groupID, err)
				}
			}
		}
	}
	return nil
}

// validateNativeOfferNames refuses purchasable offers whose plan name contains
// text that OpenCode retries automatically. A grant keeps the name it was sold
// under, and the exhausted-allowance refusal repeats it, so such a name would
// turn that terminal refusal into hidden retries. Disabled checkout skips the
// check for the same reason as the output limits: no new grant takes the name.
func validateNativeOfferNames(offers []payment.NativeCatalogOffer) error {
	for _, offer := range offers {
		if gatewayhttp.TriggersClientRetry(offer.Terms.PlanName) {
			return fmt.Errorf("native offer %s: plan name %q contains text that clients retry automatically", offer.Offer.OfferID, offer.Terms.PlanName)
		}
	}
	return nil
}

// manualTransferPolicy maps the validated manual profile to the destinations its store may retain.
// Only the explicit NOWPayments sandbox evaluation and the NOWPayments production profile admit a
// provider-issued payable address; the store refuses either policy outside its own environment.
func manualTransferPolicy(profile string) payment.NativeTransferPolicy {
	switch profile {
	case config.ManualNOWPaymentsSandboxProfile:
		return payment.NativeTransferSandboxTron
	case config.ManualNOWPaymentsProductionProfile:
		return payment.NativeTransferProductionTron
	default:
		return payment.NativeTransferSynthetic
	}
}

// nativePaymentConnection composes one provider scope without granting access to the other scope's credentials.
func nativePaymentConnection(settings config.NativePaymentsConfig, db *sql.DB, provider, profile string, options ...paymentpostgres.NativeStoreOption) (payment.NativePaymentConnection, *paymentpostgres.NativeStore, string, error) {
	var empty payment.NativePaymentConnection
	serviceSecret, callbackSecret := os.Getenv(settings.ServiceSecretEnv), os.Getenv(settings.CallbackSecretEnv)
	if !nativePaymentsSecret(serviceSecret) || !nativePaymentsSecret(callbackSecret) || serviceSecret == callbackSecret {
		return empty, nil, "", errors.New("native payments requires valid distinct private service credentials")
	}
	client, err := nativehost.New(nativehost.Config{BaseURL: settings.HostURL, ServiceSecret: serviceSecret, ApplicationID: settings.ApplicationID, PaymentAccountID: settings.PaymentAccountID, Environment: settings.Environment})
	if err != nil {
		return empty, nil, "", err
	}
	scope := payment.NativePaymentScope{ApplicationID: settings.ApplicationID, Provider: provider, PaymentAccountID: settings.PaymentAccountID, Environment: settings.Environment}
	store, err := paymentpostgres.NewNativeStore(db, scope, settings.ProducerNamespace, options...)
	if err != nil {
		return empty, nil, "", err
	}
	catalog, err := readNativePaymentCatalog(settings.CatalogFile)
	if err != nil {
		return empty, nil, "", err
	}
	for _, offer := range catalog {
		if offer.Offer.Profile != profile {
			return empty, nil, "", payment.ErrNativePurchaseConflict
		}
	}
	return payment.NativePaymentConnection{Store: store, Host: nativePaymentsHost{client: client}, Scope: scope, Offers: catalog, Enabled: settings.CheckoutEnabled, PlanChanges: settings.PlanChanges}, store, callbackSecret, nil
}

// nativePaymentsSecret validates private credential material without including it in diagnostics.
func nativePaymentsSecret(value string) bool {
	return len(value) >= 32 && len(value) <= 1024 && !strings.ContainsFunc(value, func(r rune) bool { return r <= 32 || r == 127 })
}

// readNativePaymentCatalog decodes one bounded server-owned JSON catalog without accepting unknown fields.
// An empty path is allowed when new checkout is disabled. Existing orders recover
// from their own retained snapshots and never require today's catalog for fulfillment.
func readNativePaymentCatalog(path string) ([]payment.NativeCatalogOffer, error) {
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("native payment catalog is unavailable")
	}
	defer func() { _ = file.Close() }()
	contents, err := io.ReadAll(io.LimitReader(file, 128*1024+1))
	if err != nil || len(contents) > 128*1024 {
		return nil, errors.New("native payment catalog exceeds its bound")
	}
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	var offers []payment.NativeCatalogOffer
	if err := decoder.Decode(&offers); err != nil || len(offers) > 16 {
		return nil, errors.New("invalid native payment catalog")
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return nil, errors.New("native payment catalog must contain one JSON value")
	}
	return offers, nil
}

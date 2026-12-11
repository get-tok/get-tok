package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	paymenthttp "github.com/TokenFlux/TokenRouter/internal/payment/httpapi"
	"github.com/TokenFlux/TokenRouter/internal/payment/nativehost"
	paymentpostgres "github.com/TokenFlux/TokenRouter/internal/payment/postgres"
)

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

// provideNativePayments validates enabled deployment inputs before mounting any payment route.
// The existing database owner retains its pool lifetime. Catalog and credentials
// are copied at construction; no order, provider mutation or native allowance is
// created during application assembly, and new collection requires its separate flag.
func provideNativePayments(cfg *config.Config, db *sql.DB, manager *lifecycle.Manager) (*nativePaymentsRuntime, error) {
	result := &nativePaymentsRuntime{}
	settings := cfg.NativePayments
	if !settings.Enabled {
		return result, nil
	}
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	primary, store, secret, err := nativePaymentConnection(settings, db, "paddle", "monthly")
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
	service, err := payment.NewNativeRecurring(primary.Store, primary.Host, primary.Scope, primary.Offers, primary.Enabled, additional...)
	if err != nil {
		return nil, err
	}
	result.Service, result.Store = service, store
	result.Handler = paymenthttp.NewNativePaymentsHandler(service, store, secret, manualRoutes...)
	if settings.Manual.Enabled {
		// Only the one-time scope depends on provider notifications that can be lost for good.
		registerNativePaymentRefresh(manager, service)
	}
	return result, nil
}

// manualTransferPolicy maps the validated manual profile to the destinations its store may retain.
// Only the explicit NOWPayments sandbox evaluation admits a provider-issued payable address.
func manualTransferPolicy(profile string) payment.NativeTransferPolicy {
	if profile == config.ManualNOWPaymentsSandboxProfile {
		return payment.NativeTransferSandboxTron
	}
	return payment.NativeTransferSynthetic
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
	return payment.NativePaymentConnection{Store: store, Host: nativePaymentsHost{client: client}, Scope: scope, Offers: catalog, Enabled: settings.CheckoutEnabled}, store, callbackSecret, nil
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

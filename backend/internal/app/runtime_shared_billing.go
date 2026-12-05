package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry/logging"
	"github.com/TokenFlux/TokenRouter/internal/usage"
	usagepostgres "github.com/TokenFlux/TokenRouter/internal/usage/postgres"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
	"github.com/get-tok/get-tok/backend/shared-billing/flexprice"
	sharedpostgres "github.com/get-tok/get-tok/backend/shared-billing/postgres"
)

// runtime_shared_billing.go registers opt-in completion recovery and observation
// delivery with the application's existing resource lifecycle. Recording and
// sending have distinct default-off switches. Neither constructor opens a new
// service, provisions a provider customer, or performs a network request. The
// configured immutable connection reference must match the reference captured
// in each event; binding changes cannot redirect accepted observations during
// later replay or change the native payer and charging authority.
//
// One joined worker runs bounded passes against caller-owned PostgreSQL and a
// five-second HTTP client. Recovery invalidates balance and rate caches instead
// of replaying additive decrements, and repairs analysis from retained receipts.
// Native auth invalidation remains best effort with its existing fallback.
// Sending acknowledges publisher acceptance only; ambiguous external outcomes
// stay held. Shutdown cancels and joins before shared resources are released.

// sharedBillingRuntimeReady marks registered recovery and delivery lifecycle hooks.
type sharedBillingRuntimeReady struct{}

// sharedBillingSink restricts observations to their immutable configured connection.
type sharedBillingSink struct {
	connectionRef string                  // dedicated provider tenant and environment reference
	tenantRef     string                  // expected provider tenant routing scope
	environmentID string                  // expected observation environment identity
	client        sharedbilling.UsageSink // provider adapter with bounded HTTP requests
}

// provideSharedBillingRuntime constructs gated host recovery and delivery.
// An entirely disabled deployment registers no worker and needs no provider
// configuration. Enabled recording can recover independently of external delivery.
func provideSharedBillingRuntime(cfg *config.Config, db *sql.DB, store *billingpostgres.SettlementStore, eligibility *billing.Eligibility, keys *apikey.APIKeyService, usageStore *usagepostgres.Store, aggregation *usage.DashboardAggregationService, manager *lifecycle.Manager) (*sharedBillingRuntimeReady, error) {
	c := cfg.Billing.SharedUsageShadow
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if !c.Enabled {
		return &sharedBillingRuntimeReady{}, nil
	}
	var dispatcher *sharedbilling.Dispatcher
	var transport *http.Transport
	if c.DispatchEnabled {
		outbox, err := sharedpostgres.NewStore(db)
		if err != nil {
			return nil, err
		}
		transport = &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, MaxIdleConns: 10, MaxIdleConnsPerHost: 10, IdleConnTimeout: time.Minute, TLSHandshakeTimeout: 5 * time.Second}
		client, err := flexprice.NewClient(flexprice.Config{BaseURL: c.BaseURL, APIKey: c.APIKey, EnvironmentID: c.EnvironmentID, HTTPClient: &http.Client{Timeout: 5 * time.Second, Transport: transport}})
		if err != nil {
			transport.CloseIdleConnections()
			return nil, err
		}
		dispatcher = &sharedbilling.Dispatcher{Store: outbox, Sink: sharedBillingSink{connectionRef: c.ConnectionRef, tenantRef: c.TenantRef, environmentID: c.EnvironmentID, client: client}, Config: sharedbilling.DispatcherConfig{BatchSize: 10, LeaseDuration: 2 * time.Minute, MaxAttempts: 10, MaxDeliveryAge: 24 * time.Hour, AllowAmbiguousRetry: false}}
	}
	reconcile := func(ctx context.Context, cmd billing.UsageBillingCommand, result *billing.UsageBillingApplyResult) (bool, error) {
		if err := eligibility.InvalidateUserBalance(ctx, cmd.UserID); err != nil {
			return false, err
		}
		if err := eligibility.InvalidateAPIKeyRateLimit(ctx, cmd.APIKeyID); err != nil {
			return false, err
		}
		if keys != nil {
			keys.InvalidateAuthCacheByUserID(ctx, cmd.UserID)
			if cmd.ActorUserID > 0 && cmd.ActorUserID != cmd.UserID {
				keys.InvalidateAuthCacheByUserID(ctx, cmd.ActorUserID)
			}
		}
		return aggregation.ReconcileCommittedUsage(ctx, func(repairCtx context.Context) (bool, error) {
			return usageStore.ReconcileSharedBilling(repairCtx, cmd, result)
		})
	}
	var cancel context.CancelFunc
	var done chan struct{}
	manager.Register(lifecycle.Hook{
		Name: "SharedBillingShadow", StartOrder: 982, StopOrder: shutdownStageProducers,
		Start: func(context.Context) error {
			var runCtx context.Context
			runCtx, cancel = context.WithCancel(context.Background())
			done = make(chan struct{})
			go func() { defer close(done); runSharedBilling(runCtx, store, reconcile, dispatcher) }()
			return nil
		},
		Stop: func(ctx context.Context) error {
			if cancel != nil {
				cancel()
				select {
				case <-done:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if transport != nil {
				transport.CloseIdleConnections()
			}
			return nil
		},
	})
	return &sharedBillingRuntimeReady{}, nil
}

// IngestUsage rejects a stale connection before the provider adapter can send.
// An unclassified mismatch is held by the dispatcher for explicit reconciliation;
// routing changes never substitute the current binding for accepted evidence.
func (s sharedBillingSink) IngestUsage(ctx context.Context, event sharedbilling.UsageEvent) (*sharedbilling.IngestResult, error) {
	if event.Properties["provider_connection_ref"] != s.connectionRef || event.Properties["provider_tenant_ref"] != s.tenantRef || event.Properties["provider_environment_id"] != s.environmentID {
		return nil, errors.New("shared billing observation connection mismatch")
	}
	return s.client.IngestUsage(ctx, event)
}

// runSharedBilling owns bounded database recovery and delivery until shutdown.
// Each pass has an independent deadline; failure leaves durable state recoverable
// or held and emits a fixed diagnostic without customer or credential contents.
func runSharedBilling(ctx context.Context, store *billingpostgres.SettlementStore, reconcile billingpostgres.SharedUsageReconcile, dispatcher *sharedbilling.Dispatcher) {
	failed := false
	for ctx.Err() == nil {
		pass, cancel := context.WithTimeout(ctx, time.Minute)
		_, recoveryErr := store.ReplaySharedUsage(pass, 10, reconcile)
		var deliveryErr error
		if dispatcher != nil {
			_, deliveryErr = dispatcher.RunOnce(pass)
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		if recoveryErr != nil || deliveryErr != nil {
			if !failed {
				logging.LegacyPrintf("service.billing", "shared billing shadow work remains pending or held; reconcile durable state")
			}
			failed = true
		} else {
			failed = false
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

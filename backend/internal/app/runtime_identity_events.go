package app

import (
	"context"
	"database/sql"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	identityprovider "github.com/TokenFlux/TokenRouter/internal/identity/provider"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry/logging"
)

// runtime_identity_events.go registers the ordinary lifecycle recipient with
// the application's existing resource manager. Explicit broker configuration
// binds one preprovisioned durable consumer, while the account store and status
// workload retain their existing ownership. Construction creates no user,
// consumes no event and changes no shared-identity policy or feature switch.
//
// Startup authenticates the broker before admitting the worker. Its one loop
// processes bounded calls under a manager-owned cancellation context and emits
// fixed failure diagnostics without event or credential contents. Shutdown
// cancels and joins that loop before closing its broker and HTTP transports;
// shared PostgreSQL resources remain available until the producer stage ends.
// Reconstructing this runtime after an outage reuses the same durable inbox and
// broker consumer, so uncertain earlier acknowledgements remain ordinary replay.

// centralEventRuntimeReady requires lifecycle recipient registration before application startup completes.
type centralEventRuntimeReady struct{}

// provideCentralEventRuntime composes ordinary delivery from existing identity
// ports and separately owned network adapters. An absent broker endpoint starts
// no worker; complete configuration must validate before lifecycle registration.
//
// The manager publishes cancellation and completion fields during its serialized
// startup. Stop reads them only afterward and waits for the sole loop before
// closing dependencies. If its caller's stop deadline expires, the unfinished
// hook returns an error under the manager's existing resource-preservation rule.
// Neither a failed event nor an uncertain ACK is retried inside its transaction;
// the configured durable redelivery policy and retained inbox own recovery.
// @project-doc docs/architecture/system_architecture.md#startup_and_shutdown
func provideCentralEventRuntime(cfg *config.Config, db *sql.DB, graph *identityAuthGraph, manager *lifecycle.Manager) (*centralEventRuntimeReady, error) {
	c := cfg.CentralIdentity
	if c.LifecycleBrokerURL == "" {
		return &centralEventRuntimeReady{}, nil
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	status := identityprovider.NewCentralEventStatusClient(identityprovider.CentralAuthorityOptions{
		BaseURL: c.APIURL, TokenURL: c.IssuerURL + "/protocol/openid-connect/token",
		WorkloadClientID: c.WorkloadClientID, WorkloadClientSecret: c.WorkloadClientSecret,
	})
	store := identitypostgres.NewCentralSessionStore(db, graph.Client, graph.State, time.Now)
	policy := identity.CentralConsumerPolicy{ConsumerID: c.ConsumerID, AuthorityIncarnation: c.AuthorityIncarnation, OrdinaryPolicyID: "gettok-ordinary-login", OrdinaryPolicyVersion: 1}
	consumer, err := identity.NewCentralEventConsumer(status, store, policy, time.Now)
	if err != nil {
		status.CloseIdleConnections()
		return nil, err
	}
	options := identityprovider.CentralEventBrokerOptions{
		ServerURL: c.LifecycleBrokerURL, User: c.LifecycleBrokerUser,
		Password: c.LifecycleBrokerPassword, Stream: c.LifecycleStream, Durable: c.LifecycleDurable,
		ConsumerID: c.ConsumerID, AuthorityIncarnation: c.AuthorityIncarnation, TestLoopback: c.TestLoopback,
	}
	var subscriber *identityprovider.CentralEventSubscriber
	var cancel context.CancelFunc
	var done chan struct{}
	manager.Register(lifecycle.Hook{
		Name: "CentralIdentityLifecycleEvents", StartOrder: 981, StopOrder: shutdownStageProducers,
		Start: func(ctx context.Context) error {
			var err error
			subscriber, err = identityprovider.OpenCentralEventSubscriber(ctx, options, consumer)
			if err != nil {
				status.CloseIdleConnections()
				return err
			}
			// The lifecycle owns this context after startup returns. Its stop hook
			// cancels and joins the loop before any dependent storage is released.
			var runCtx context.Context
			runCtx, cancel = context.WithCancel(context.Background())
			done = make(chan struct{})
			go func() {
				defer close(done)
				runCentralEvents(runCtx, subscriber)
			}()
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
			if subscriber != nil {
				if err := subscriber.Close(ctx); err != nil {
					return err
				}
			}
			status.CloseIdleConnections()
			return nil
		},
	})
	return &centralEventRuntimeReady{}, nil
}

// runCentralEvents owns the finite pull loop until lifecycle cancellation.
// Errors leave broker delivery pending and emit a fixed transition diagnostic;
// a bounded wait prevents transport refusal from becoming a busy retry loop.
func runCentralEvents(ctx context.Context, subscriber *identityprovider.CentralEventSubscriber) {
	failed := false
	for ctx.Err() == nil {
		consumed, err := subscriber.ConsumeNext(ctx)
		if err == nil {
			if consumed {
				failed = false
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if !failed {
			logging.LegacyPrintf("service.identity", "central lifecycle delivery is incomplete; retained inbox and broker state require reconciliation")
			failed = true
		}
		// Retry scheduling belongs to this joined worker, not an untracked timer.
		// Cancellation wins without acknowledging the failed or incomplete delivery.
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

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

// runtime_identity.go registers opt-in terminal participation with the existing
// application lifecycle. Construction performs no network or storage operation;
// a separate terminal client and the existing local identity persistence owner
// are assembled before lifecycle startup can admit polling.
//
// The producer-stage stop cancels and waits for the sole polling loop before
// shared PostgreSQL participants or HTTP resources can close. Credential refresh
// belongs to that same call context, so no detached grant outlives the worker's
// completion. The lifecycle manager serializes startup and its one cleanup
// attempt; the captured cancellation and completion fields are written only by
// startup and read after startup has completed. Timeout reports unfinished work
// and leaves active dependencies under the manager's existing shutdown rules.

// centralClosureRuntimeReady requires terminal lifecycle registration before application startup completes.
type centralClosureRuntimeReady struct{}

// provideCentralClosureRuntime binds a separate terminal transport and the
// existing transactional identity store, registering their shared polling owner.
// Disabled configuration creates no client or worker. Enabled configuration
// must pass exact credential separation before registration, and cleanup waits
// for the worker even when application startup later fails or is rolled back.
// The registered hook owns the loop's context and completion channel, while
// dependency ordering remains with the existing lifecycle manager. Repeated
// cleanup uses that manager's shared attempt instead of restarting polling.
// @project-doc docs/architecture/system_architecture.md#startup_and_shutdown
func provideCentralClosureRuntime(cfg *config.Config, db *sql.DB, graph *identityAuthGraph, manager *lifecycle.Manager) (*centralClosureRuntimeReady, error) {
	c := cfg.CentralIdentity
	if !c.ClosureEnabled {
		return &centralClosureRuntimeReady{}, nil
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	client := identityprovider.NewCentralClosureClient(identityprovider.CentralAuthorityOptions{BaseURL: c.APIURL, TokenURL: c.IssuerURL + "/protocol/openid-connect/token", WorkloadClientID: c.TerminalClientID, WorkloadClientSecret: c.TerminalClientSecret})
	store := identitypostgres.NewCentralSessionStore(db, graph.Client, graph.State, time.Now)
	consumer, err := identity.NewCentralClosureConsumer(client, store, c.AuthorityIncarnation)
	if err != nil {
		client.CloseIdleConnections()
		return nil, err
	}
	var cancel context.CancelFunc
	var done chan struct{}
	manager.Register(lifecycle.Hook{
		Name: "CentralIdentityClosures", StartOrder: 980, StopOrder: shutdownStageProducers,
		Start: func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			// The manager owns this background context after startup returns. Its
			// stop hook cancels the loop and waits before releasing shared dependencies.
			var runCtx context.Context
			runCtx, cancel = context.WithCancel(context.Background())
			done = make(chan struct{})
			go func() {
				defer close(done)
				consumer.Run(runCtx, func(error) {
					logging.LegacyPrintf("service.identity", "central closure scan failed; pending obligations will be retried")
				})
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
			client.CloseIdleConnections()
			return nil
		},
	})
	return &centralClosureRuntimeReady{}, nil
}

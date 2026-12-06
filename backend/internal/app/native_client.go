package app

import (
	"context"
	"database/sql"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	identityhttp "github.com/TokenFlux/TokenRouter/internal/identity/httpapi"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry/logging"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	"github.com/TokenFlux/TokenRouter/internal/usage"
)

// native_client.go assembles the optional first-party Desktop authorization
// profile from existing native account, subscription, key and analytics owners.
// Disabled configuration exposes no native authorization routes. Enabled
// configuration requires a canonical resource and an authority epoch maintained
// outside database backups, preventing a restored grant from reviving authority
// before the documented recovery procedure establishes a fresh deployment epoch.
//
// Native cleanup uses the existing application lifecycle. A single producer
// scans durable retirement obligations and retries exact native-key deletion;
// request handlers already committed denial before cleanup starts. Shutdown
// cancels and joins that worker before shared database resources close. The
// exposed store also supplies the gateway's uncached managed-credential check.

// nativeClientRuntime joins optional HTTP authority with primary-database admission checks.
type nativeClientRuntime struct {
	Service *identity.NativeClientService       // approved application operation owner
	Store   *identitypostgres.NativeClientStore // uncached native credential authority
	Central *identity.CentralFlow               // configured existing central authority owner
}

// provideNativeClient creates the explicit optional native application profile.
// Construction validates deployment configuration before any route receives the
// service. The resource adapter reuses native subscription facts and key policy,
// while the store durably retains incomplete revocations across process restarts.
// Its worker belongs to the existing lifecycle manager, which orders cancellation
// and completion before database shutdown. No credential, account or allowance
// is created during composition, and disabled installations retain no worker.
func provideNativeClient(cfg *config.Config, db *sql.DB, users *identitypostgres.UserStore, keys *apikey.APIKeyService, subscriptions billing.UserSubscriptionRepository, reports *usage.UsageService, calendar timezone.Calendar, manager *lifecycle.Manager, central *identityhttp.CentralHandler) (*nativeClientRuntime, error) {
	result := &nativeClientRuntime{}
	if !cfg.NativeClient.Enabled {
		return result, nil
	}
	if err := cfg.NativeClient.Validate(); err != nil {
		return nil, err
	}
	store, err := identitypostgres.NewNativeClientStore(db, cfg.NativeClient.Origin, cfg.NativeClient.AuthorityEpoch, central.Flow)
	if err != nil {
		return nil, err
	}
	resources := nativeClientResources{db: db, subscriptions: subscriptions, keys: keys, usage: reports, calendar: calendar, origin: cfg.NativeClient.Origin}
	service, err := identity.NewNativeClientService(cfg.NativeClient.Origin, store, users, nativeRecipientKeys{keys: keys}, resources, central.Flow)
	if err != nil {
		return nil, err
	}
	result.Service, result.Store, result.Central = service, store, central.Flow
	var cancel context.CancelFunc
	var done chan struct{}
	manager.Register(lifecycle.Hook{
		Name: "NativeClientRetirements", StartOrder: 981, StopOrder: shutdownStageProducers,
		Start: func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var runCtx context.Context
			runCtx, cancel = context.WithCancel(context.Background())
			done = make(chan struct{})
			go func() {
				defer close(done)
				ticker := time.NewTicker(15 * time.Second)
				defer ticker.Stop()
				for {
					if err := service.RecoverRevocations(runCtx); err != nil && runCtx.Err() == nil {
						logging.LegacyPrintf("service.identity", "native credential retirement remains pending")
					}
					select {
					case <-runCtx.Done():
						return
					case <-ticker.C:
					}
				}
			}()
			return nil
		},
		Stop: func(ctx context.Context) error {
			if cancel == nil {
				return nil
			}
			cancel()
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	return result, nil
}

// checkCentralAuthority keeps the financial transaction inside the Identity owner.
// Fresh remote observation already occurred through the managed-key check before
// admission opened this transaction. This callback only rechecks retained proof
// and current durable fences under central binding and session locks. Disabled
// central configuration cannot authorize a stored central grant, and the billing
// adapter separately compares its final native-grant session reference after
// acquiring its own payer and grant locks. No remote I/O runs in this callback.
func (r *nativeClientRuntime) checkCentralAuthority(ctx context.Context, tx *sql.Tx, userID int64, digest string) error {
	if r == nil || r.Central == nil {
		return identity.ErrCentralProofRequired
	}
	return identitypostgres.CheckNativeCentralSessionTx(ctx, tx, userID, digest, r.Central.Options.Policy)
}

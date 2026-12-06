package app

import (
	"context"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry/logging"
	"github.com/TokenFlux/TokenRouter/internal/usage"
	usagepostgres "github.com/TokenFlux/TokenRouter/internal/usage/postgres"
)

// native_usage_recovery.go registers recovery of durably measured native work.
// The existing application lifecycle starts the worker after storage assembly
// and joins it before database shutdown. Checkout availability is independent:
// accepted usage still settles and repairs analytics while new payment collection
// is disabled. Disabling the entire native authority requires draining this work.
//
// Recovery never invokes a model or payment provider. Billing retains its original
// command and financial deduplication, and the established usage store repairs
// only an existing matching analytical row under the normal aggregate exclusion.
// Missing observations remain explicit retained obligations. Bounded attempts
// and deadlines prevent unavailable storage or analytics from creating an
// unbounded worker or silently discarding accepted customer and operator costs.

// registerNativeUsageRecovery gives the existing lifecycle one joined billing worker.
// Every pass has a deadline independent of incoming requests. The worker checks
// retained commands rather than re-executing upstream work, and shutdown cancels
// the current pass before waiting for database-dependent processing to finish.
//
// Financial replay and analysis repair remain separate confirmations of the same
// retained completion. The existing aggregation boundary excludes concurrent
// aggregate mutation while repairing a matching row. Recovery continues while
// checkout is disabled and never obtains new model authority or retries an
// external payment operation to make progress.
func registerNativeUsageRecovery(manager *lifecycle.Manager, store *billingpostgres.SettlementStore, keys *apikey.APIKeyService, logs *usagepostgres.Store, aggregation *usage.DashboardAggregationService) {
	reconcile := func(ctx context.Context, cmd billing.UsageBillingCommand, result *billing.UsageBillingApplyResult) (bool, error) {
		keys.InvalidateAuthCacheByUserID(ctx, cmd.UserID)
		return aggregation.ReconcileCommittedUsage(ctx, func(repairCtx context.Context) (bool, error) {
			return logs.ReconcileSharedBilling(repairCtx, cmd, result)
		})
	}
	var cancel context.CancelFunc
	var done chan struct{}
	manager.Register(lifecycle.Hook{
		Name: "NativeUsageRecovery", StartOrder: 983, StopOrder: shutdownStageProducers,
		Start: func(context.Context) error {
			var run context.Context
			run, cancel = context.WithCancel(context.Background())
			done = make(chan struct{})
			go func() {
				defer close(done)
				ticker := time.NewTicker(15 * time.Second)
				defer ticker.Stop()
				for {
					pass, stop := context.WithTimeout(run, 30*time.Second)
					_, err := store.RecoverNativeUsage(pass, reconcile)
					stop()
					if err != nil && run.Err() == nil {
						logging.LegacyPrintf("service.billing", "native measured usage recovery remains pending")
					}
					select {
					case <-run.Done():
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
}

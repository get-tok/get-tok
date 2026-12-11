package app

import (
	"context"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry/logging"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_payment_refresh.go recovers lost provider notifications for waiting
// one-time purchases. NOWPayments retries an IPN only a configured number of
// times, so a buyer who paid while GetTok was unreachable would otherwise wait
// for an operator. The worker asks the private payment host to read the buyer's
// own transactions; the SDK still applies its completion rules and the evidence
// callback still owns every grant. It never creates a payment or retries one.

const (
	nativePaymentRefreshInterval = 30 * time.Second // Pause between recovery passes.
	nativePaymentRefreshDeadline = 25 * time.Second // Upper bound for one pass.
	nativePaymentRefreshLimit    = 20               // Purchases read per scope and pass.
)

// registerNativePaymentRefresh joins the recovery worker to the application lifecycle.
// Shutdown cancels the current pass and waits for it before storage closes.
func registerNativePaymentRefresh(manager *lifecycle.Manager, service *payment.NativeRecurring) {
	var cancel context.CancelFunc
	var done chan struct{}
	manager.Register(lifecycle.Hook{
		Name: "NativePaymentRefresh", StartOrder: 984, StopOrder: shutdownStageProducers,
		Start: func(context.Context) error {
			var run context.Context
			run, cancel = context.WithCancel(context.Background())
			done = make(chan struct{})
			go func() {
				defer close(done)
				ticker := time.NewTicker(nativePaymentRefreshInterval)
				defer ticker.Stop()
				for {
					select {
					case <-run.Done():
						return
					case <-ticker.C:
					}
					pass, stop := context.WithTimeout(run, nativePaymentRefreshDeadline)
					_, err := service.RefreshPending(pass, nativePaymentRefreshLimit)
					stop()
					if err != nil && run.Err() == nil {
						logging.LegacyPrintf("service.payment", "native payment refresh remains pending")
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

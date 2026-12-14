package app

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"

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
	// A pass can wait for a few reads, each bounded by payment.NativeRefreshCallBudget.
	nativePaymentRefreshDeadline = 3 * payment.NativeRefreshCallBudget
	nativePaymentRefreshLimit    = 20 // Reads per scope and pass.
	nativePaymentRefreshLogLimit = 5  // Failure lines per pass; the summary keeps the total.
)

// nativePendingRefresher is the recovery capability the worker needs from the native service.
type nativePendingRefresher interface {
	// RefreshPending reads due waiting purchases and reports each failure separately.
	RefreshPending(context.Context, int) (payment.NativeRefreshReport, error)
}

// nativePaymentRefresher runs recovery passes and counts consecutive failed passes for operators.
// Logs carry purchase IDs, providers and error kinds, never provider bodies, addresses or credentials.
type nativePaymentRefresher struct {
	service      nativePendingRefresher
	interval     time.Duration
	deadline     time.Duration
	failedPasses int // Consecutive passes that ended with at least one failure.
}

// pass runs one bounded recovery pass and logs its outcome. Shutdown is not a failure.
func (r *nativePaymentRefresher) pass(ctx context.Context) {
	pass, stop := context.WithTimeout(ctx, r.deadline)
	report, err := r.service.RefreshPending(pass, nativePaymentRefreshLimit)
	stop()
	if ctx.Err() != nil {
		return
	}
	log := logging.L().With(zap.String("component", "service.payment"))
	if err == nil {
		if r.failedPasses > 0 {
			log.Info("native payment refresh recovered", zap.Int("failed_passes", r.failedPasses), zap.Int("refreshed", report.Refreshed))
		}
		r.failedPasses = 0
		return
	}
	r.failedPasses++
	log.Warn("native payment refresh pass failed",
		zap.Int("failures", max(len(report.Failures), 1)), zap.Int("refreshed", report.Refreshed),
		zap.Int("deferred", report.Deferred), zap.Int("scanned", report.Scanned),
		zap.Int("failed_passes", r.failedPasses), zap.String("error_kind", nativeRefreshErrorKind(err)))
	for _, failure := range report.Failures[:min(len(report.Failures), nativePaymentRefreshLogLimit)] {
		stage := "read"
		if failure.PurchaseID == "" {
			stage = "list"
		}
		log.Warn("native payment refresh failed",
			zap.String("provider", failure.Provider), zap.String("purchase_id", failure.PurchaseID),
			zap.String("stage", stage), zap.Int("reads", failure.Reads),
			zap.String("error_kind", nativeRefreshErrorKind(failure.Err)), zap.Int("failed_passes", r.failedPasses))
	}
}

// nativeRefreshErrorKind classifies a failure without logging its text, which can carry host responses.
func nativeRefreshErrorKind(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, payment.ErrNativePurchaseConflict):
		return "invalid_request"
	default:
		return "error"
	}
}

// registerNativePaymentRefresh joins the recovery worker to the application lifecycle.
func registerNativePaymentRefresh(manager *lifecycle.Manager, service nativePendingRefresher) {
	registerNativePaymentRefresher(manager, &nativePaymentRefresher{service: service, interval: nativePaymentRefreshInterval, deadline: nativePaymentRefreshDeadline})
}

// registerNativePaymentRefresher starts passes after each interval. Shutdown cancels
// the current pass and waits for it before storage closes.
func registerNativePaymentRefresher(manager *lifecycle.Manager, refresher *nativePaymentRefresher) {
	registerNativePaymentPasses(manager, "NativePaymentRefresh", 984, refresher.interval, refresher.pass)
}

// registerNativePaymentPasses runs pass after each interval in one background
// worker named name. Shutdown cancels the current pass and waits for it before
// storage closes.
func registerNativePaymentPasses(manager *lifecycle.Manager, name string, startOrder int, interval time.Duration, pass func(context.Context)) {
	var cancel context.CancelFunc
	var done chan struct{}
	manager.Register(lifecycle.Hook{
		Name: name, StartOrder: startOrder, StopOrder: shutdownStageProducers,
		Start: func(context.Context) error {
			var run context.Context
			run, cancel = context.WithCancel(context.Background())
			done = make(chan struct{})
			go func() {
				defer close(done)
				ticker := time.NewTicker(interval)
				defer ticker.Stop()
				for {
					select {
					case <-run.Done():
						return
					case <-ticker.C:
					}
					pass(run)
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

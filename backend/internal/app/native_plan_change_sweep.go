package app

import (
	"context"
	"time"

	"go.uber.org/zap"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/infra/telemetry/logging"
)

// native_plan_change_sweep.go ends the wait of proration credits whose upgrade
// charge never came. The evidence store holds a credit that arrives before its
// upgrade charge without restricting the grant and replays it after the next
// receipt of the purchase. This worker replays every such credit once its window
// has passed, so it is then held as adverse evidence even when no other receipt
// arrives. It runs whenever native payments are on, also with plan changes off,
// because a wait that started before the switch was turned off keeps its deadline.
// It never calls the provider.

const (
	nativeCreditSweepInterval = 5 * time.Minute // Pause between sweeps; small next to the 72-hour window.
	nativeCreditSweepDeadline = time.Minute     // Bound of one sweep's replays.
	nativeCreditSweepLimit    = 32              // Receipts replayed per sweep, least recently tried first; the rest wait for the next one.
)

// nativeCreditExpirer is the store capability the sweep needs.
type nativeCreditExpirer interface {
	// ExpireCreditWaits replays waiting proration credits whose window has passed
	// and returns how many it replayed.
	ExpireCreditWaits(context.Context, int) (int, error)
}

// nativeCreditSweep runs sweeps and counts consecutive failed ones for operators.
// Logs carry counts and error kinds, never receipt bodies or error text.
type nativeCreditSweep struct {
	store        nativeCreditExpirer
	deadline     time.Duration
	failedPasses int // Consecutive sweeps that ended with an error.
}

// pass runs one bounded sweep and logs its outcome. Shutdown is not a failure.
func (w *nativeCreditSweep) pass(ctx context.Context) {
	sweep, stop := context.WithTimeout(ctx, w.deadline)
	replayed, err := w.store.ExpireCreditWaits(sweep, nativeCreditSweepLimit)
	stop()
	if ctx.Err() != nil {
		return
	}
	log := logging.L().With(zap.String("component", "service.payment"))
	if err != nil {
		w.failedPasses++
		log.Warn("native plan change credit sweep failed", zap.Int("replayed", replayed),
			zap.Int("failed_passes", w.failedPasses), zap.String("error_kind", nativeRefreshErrorKind(err)))
		return
	}
	w.failedPasses = 0
	if replayed > 0 {
		log.Info("native plan change credits expired", zap.Int("replayed", replayed))
	}
}

// registerNativeCreditSweep joins the sweep to the application lifecycle.
func registerNativeCreditSweep(manager *lifecycle.Manager, store nativeCreditExpirer) {
	sweep := &nativeCreditSweep{store: store, deadline: nativeCreditSweepDeadline}
	registerNativePaymentPasses(manager, "NativePlanChangeCreditSweep", 985, nativeCreditSweepInterval, sweep.pass)
}

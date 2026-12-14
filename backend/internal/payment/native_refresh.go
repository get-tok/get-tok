package payment

import (
	"context"
	"errors"
	"sync"
	"time"
)

// native_refresh.go recovers lost provider notifications for waiting one-time
// purchases. A buyer who abandons a checkout leaves a purchase waiting for days,
// so reading the oldest purchases first would spend every pass on abandoned ones
// and never reach a newer paid purchase. Each scope keeps a cursor that walks all
// waiting purchases in ID order, and each purchase waits longer between reads the
// more often it was read without a result. Nothing here changes a purchase, grant
// or balance; the evidence callback still owns every grant.

const (
	// NativeRefreshCallBudget bounds one provider read. It stays above the payment
	// host's own 15 second provider and operation timeouts, so the host can report
	// its bounded outcome before this caller gives up.
	NativeRefreshCallBudget = 20 * time.Second

	nativeRefreshFirstDelay = 30 * time.Second // Wait after the first read of a purchase.
	nativeRefreshMaxDelay   = 30 * time.Minute // Longest wait between reads of one purchase.
	nativeRefreshScanPages  = 5                // Cursor pages one pass may visit per scope.
)

// NativeRefreshReport summarizes one recovery pass without provider bodies or credentials.
type NativeRefreshReport struct {
	Scanned   int                    // Waiting purchases the cursor visited.
	Refreshed int                    // Purchases whose provider read the host completed.
	Deferred  int                    // Purchases skipped until their backoff ends.
	Failures  []NativeRefreshFailure // Failed scope listings and purchase reads.
}

// NativeRefreshFailure identifies one failed listing or read for operators.
type NativeRefreshFailure struct {
	Provider   string // Configured provider of the failed scope.
	PurchaseID string // Native purchase; empty when listing the scope failed.
	Reads      int    // Reads of this purchase so far, including the failed one.
	Err        error  // Original cause, for classification only.
}

// nativeRefreshSchedule keeps one cursor per scope. A mutex serializes passes, so
// a slow pass and a shutdown cannot interleave cursor updates.
type nativeRefreshSchedule struct {
	mu      sync.Mutex                                  // Serializes passes and cursor updates.
	now     func() time.Time                            // Clock; nil selects time.Now.
	cursors map[NativePaymentScope]*nativeRefreshCursor // Scope cursors, created lazily.
}

// nativeRefreshCursor walks one scope's waiting purchases. A sweep ends when a
// page comes back short; entries not seen during that sweep are no longer
// waiting and are dropped, which bounds memory by the waiting set.
type nativeRefreshCursor struct {
	after   string                          // Last purchase ID handled in this sweep.
	sweep   uint64                          // Current sweep generation.
	backoff map[string]nativeRefreshBackoff // Waiting purchases by ID.
}

// nativeRefreshBackoff spaces repeated reads of one purchase.
type nativeRefreshBackoff struct {
	reads int       // Reads already requested.
	due   time.Time // Earliest next read.
	sweep uint64    // Last sweep that saw the purchase waiting.
}

// nativeRefreshDelay doubles the wait after every read, from 30 seconds up to 30 minutes.
func nativeRefreshDelay(reads int) time.Duration {
	delay := nativeRefreshFirstDelay
	for i := 1; i < reads && delay < nativeRefreshMaxDelay; i++ {
		delay *= 2
	}
	return min(delay, nativeRefreshMaxDelay)
}

// RefreshPending asks each scope's host to read at most limit due waiting purchases per pass.
// Failures are collected in the report and joined in the error while the remaining
// purchases are still attempted. A pass stops before a read that could outlive the
// caller's deadline and resumes there next time.
func (s *NativeRecurring) RefreshPending(ctx context.Context, limit int) (NativeRefreshReport, error) {
	var report NativeRefreshReport
	if limit < 1 || limit > 100 {
		return report, ErrNativePurchaseConflict
	}
	s.refresh.mu.Lock()
	defer s.refresh.mu.Unlock()
	if s.refresh.cursors == nil {
		s.refresh.cursors = make(map[NativePaymentScope]*nativeRefreshCursor)
	}
	for scope, route := range s.routes {
		if route.Host == nil {
			continue
		}
		cursor := s.refresh.cursors[scope]
		if cursor == nil {
			cursor = &nativeRefreshCursor{backoff: make(map[string]nativeRefreshBackoff)}
			s.refresh.cursors[scope] = cursor
		}
		if !s.refreshScope(ctx, route, cursor, limit, &report) {
			break
		}
	}
	var failed error
	for _, failure := range report.Failures {
		failed = errors.Join(failed, failure.Err)
	}
	return report, failed
}

// refreshScope advances one scope's cursor. It returns false when the caller's
// remaining time cannot cover another read, so the whole pass stops.
func (s *NativeRecurring) refreshScope(ctx context.Context, route NativePaymentConnection, cursor *nativeRefreshCursor, limit int, report *NativeRefreshReport) bool {
	now := time.Now
	if s.refresh.now != nil {
		now = s.refresh.now
	}
	reads := 0 // Failed reads count too, so an unavailable host cannot stretch one pass.
	for page := 0; page < nativeRefreshScanPages && reads < limit; page++ {
		pending, err := route.Store.PendingCollection(ctx, cursor.after, limit)
		if err != nil {
			report.Failures = append(report.Failures, NativeRefreshFailure{Provider: route.Scope.Provider, Err: err})
			return ctx.Err() == nil
		}
		for _, purchase := range pending {
			if reads == limit {
				return true
			}
			state := cursor.backoff[purchase.ID]
			state.sweep = cursor.sweep
			waiting := purchase.Catalog.Offer.Profile == "one_time" && purchase.SDKIntentID != "" &&
				(purchase.State == "pending" || purchase.State == "unknown")
			if waiting && now().Before(state.due) {
				report.Deferred++
			} else if waiting {
				if !nativeRefreshBudget(ctx) {
					return false
				}
				call, stop := context.WithTimeout(ctx, NativeRefreshCallBudget)
				err := route.Host.Refresh(call, purchase)
				stop()
				reads++
				state.reads++
				state.due = now().Add(nativeRefreshDelay(state.reads))
				if err != nil {
					report.Failures = append(report.Failures, NativeRefreshFailure{Provider: route.Scope.Provider, PurchaseID: purchase.ID, Reads: state.reads, Err: err})
				} else {
					report.Refreshed++
				}
			}
			cursor.backoff[purchase.ID] = state
			cursor.after = purchase.ID
			report.Scanned++
		}
		if len(pending) < limit {
			// The waiting set is exhausted; the next pass starts a new sweep from the first ID.
			for id, state := range cursor.backoff {
				if state.sweep != cursor.sweep {
					delete(cursor.backoff, id)
				}
			}
			cursor.after = ""
			cursor.sweep++
			return true
		}
	}
	return true
}

// nativeRefreshBudget reports whether the caller can still wait for one full read.
func nativeRefreshBudget(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	deadline, ok := ctx.Deadline()
	return !ok || time.Until(deadline) >= NativeRefreshCallBudget
}

package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// refreshServiceFixture returns scripted reports and can block a pass until it is canceled.
type refreshServiceFixture struct {
	mu      sync.Mutex
	reports []payment.NativeRefreshReport // Reports for successive passes; the last repeats.
	block   bool                          // Wait for cancellation inside the pass.
	calls   chan struct{}                 // Signals each started pass.
	stopped chan error                    // Receives the context error of a blocked pass.
}

// RefreshPending returns the next scripted report and joins its failures like the service does.
func (f *refreshServiceFixture) RefreshPending(ctx context.Context, _ int) (payment.NativeRefreshReport, error) {
	f.mu.Lock()
	report := f.reports[0]
	if len(f.reports) > 1 {
		f.reports = f.reports[1:]
	}
	f.mu.Unlock()
	if f.calls != nil {
		f.calls <- struct{}{}
	}
	if f.block {
		<-ctx.Done()
		f.stopped <- ctx.Err()
		return report, ctx.Err()
	}
	var failed error
	for _, failure := range report.Failures {
		failed = errors.Join(failed, failure.Err)
	}
	return report, failed
}

// TestNativePaymentRefreshLogsJoinedFailures checks the errors.Join branch: every
// failure keeps its purchase, stage and kind, the failed-pass counter grows across
// passes and a clean pass resets it. No error text is logged.
func TestNativePaymentRefreshLogsJoinedFailures(t *testing.T) {
	logs, restore := captureHandlerStructuredLog(t)
	defer restore()
	failing := payment.NativeRefreshReport{Refreshed: 1, Scanned: 3, Failures: []payment.NativeRefreshFailure{
		{Provider: "nowpayments", PurchaseID: "purchase-a", Reads: 2, Err: context.DeadlineExceeded},
		{Provider: "nowpayments", Err: errors.New("secret-bearing host response")},
	}}
	service := &refreshServiceFixture{reports: []payment.NativeRefreshReport{failing, failing, {Refreshed: 2}}}
	refresher := &nativePaymentRefresher{service: service, interval: time.Hour, deadline: time.Minute}

	refresher.pass(context.Background())
	if refresher.failedPasses != 1 || !logs.ContainsMessageAtLevel("native payment refresh pass failed", "warn") {
		t.Fatalf("failed pass was not counted and logged: %d", refresher.failedPasses)
	}
	if value, ok := logs.FieldValueForMessage("native payment refresh failed", "purchase_id"); !ok || value != "purchase-a" {
		t.Fatalf("purchase id missing from failure log: %v", value)
	}
	for field, want := range map[string]string{"stage": "list", "error_kind": "timeout", "provider": "nowpayments"} {
		if !logs.ContainsFieldValue(field, want) {
			t.Fatalf("failure log has no %s=%s", field, want)
		}
	}
	if logs.ContainsFieldValue("error", "") || logs.ContainsMessageAtLevel("secret-bearing", "warn") {
		t.Fatal("failure log carried raw error text")
	}

	refresher.pass(context.Background())
	if refresher.failedPasses != 2 || !logs.ContainsFieldValue("failed_passes", "2") {
		t.Fatalf("consecutive failed passes were not counted: %d", refresher.failedPasses)
	}
	refresher.pass(context.Background())
	if refresher.failedPasses != 0 || !logs.ContainsMessageAtLevel("native payment refresh recovered", "info") {
		t.Fatalf("clean pass did not reset the counter: %d", refresher.failedPasses)
	}
}

// TestNativePaymentRefreshLifecycle starts passes on the interval and makes Stop cancel
// and wait for a pass in flight, without logging the shutdown as a failure.
func TestNativePaymentRefreshLifecycle(t *testing.T) {
	logs, restore := captureHandlerStructuredLog(t)
	defer restore()
	service := &refreshServiceFixture{
		reports: []payment.NativeRefreshReport{{}}, block: true,
		calls: make(chan struct{}, 1), stopped: make(chan error, 1),
	}
	manager := lifecycle.New()
	registerNativePaymentRefresher(manager, &nativePaymentRefresher{service: service, interval: 5 * time.Millisecond, deadline: time.Minute})
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-service.calls:
	case <-time.After(5 * time.Second):
		t.Fatal("no pass started after the interval")
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := manager.Stop(stopCtx); err != nil {
		t.Fatalf("stop did not wait for the pass: %v", err)
	}
	select {
	case err := <-service.stopped:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pass ended by %v, not by shutdown", err)
		}
	default:
		t.Fatal("stop returned before the pass observed cancellation")
	}
	if logs.ContainsMessageAtLevel("native payment refresh", "warn") {
		t.Fatal("shutdown was logged as a refresh failure")
	}
}

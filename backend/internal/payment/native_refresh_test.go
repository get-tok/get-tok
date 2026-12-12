package payment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// refreshStoreFixture lists waiting purchases in ID order after a cursor, like the SQL store.
// Purchases leave the waiting set when the fixture host marks them paid.
type refreshStoreFixture struct {
	NativePurchaseRepository
	purchases []NativePurchase // Waiting and paid purchases, in ID order.
	listErr   error            // Failure returned by the next listing.
}

// refreshHostFixture records reads; a read of a paid-but-unnotified purchase completes it.
type refreshHostFixture struct {
	NativePaymentHost
	store  *refreshStoreFixture
	paid   string          // Purchase whose provider payment finished with a lost notification.
	failed map[string]bool // Purchases whose read fails.
	reads  []string        // Purchase IDs in read order.
}

// PendingCollection returns at most limit waiting purchases whose ID follows afterID.
func (s *refreshStoreFixture) PendingCollection(_ context.Context, afterID string, limit int) ([]NativePurchase, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	var page []NativePurchase
	for _, purchase := range s.purchases {
		if purchase.ID > afterID && purchase.State == "pending" && len(page) < limit {
			page = append(page, purchase)
		}
	}
	return page, nil
}

// Refresh records the read and settles the paid purchase as the evidence callback would.
func (h *refreshHostFixture) Refresh(_ context.Context, purchase NativePurchase) error {
	h.reads = append(h.reads, purchase.ID)
	if h.failed[purchase.ID] {
		return errors.New("host unavailable")
	}
	if purchase.ID == h.paid {
		for i := range h.store.purchases {
			if h.store.purchases[i].ID == purchase.ID {
				h.store.purchases[i].State = "active"
			}
		}
	}
	return nil
}

// newRefreshFixture builds a service with stuck abandoned purchases and one newer paid purchase.
func newRefreshFixture(stuck int) (*NativeRecurring, *refreshStoreFixture, *refreshHostFixture, *time.Time) {
	store := &refreshStoreFixture{}
	for i := range stuck {
		store.purchases = append(store.purchases, refreshPurchase(fmt.Sprintf("p%02d", i)))
	}
	store.purchases = append(store.purchases, refreshPurchase("p99"))
	host := &refreshHostFixture{store: store, paid: "p99", failed: map[string]bool{}}
	scope := NativePaymentScope{ApplicationID: "gettok", Provider: "nowpayments", PaymentAccountID: "sandbox", Environment: "sandbox"}
	clock := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	service := &NativeRecurring{routes: map[NativePaymentScope]NativePaymentConnection{scope: {Store: store, Host: host, Scope: scope}}}
	service.refresh.now = func() time.Time { return clock }
	return service, store, host, &clock
}

// refreshPurchase returns a waiting one-time purchase with an SDK intent to read.
func refreshPurchase(id string) NativePurchase {
	purchase := NativePurchase{ID: id, State: "pending", SDKIntentID: "intent-" + id}
	purchase.Catalog.Offer.Profile = "one_time"
	return purchase
}

// TestNativeRefreshReachesNewPaidPurchaseBehindStuckOnes is the regression for
// oldest-first starvation: abandoned purchases stay waiting for two days, and a
// pass limited to the oldest few must still reach a newer paid purchase whose
// notification was lost.
func TestNativeRefreshReachesNewPaidPurchaseBehindStuckOnes(t *testing.T) {
	service, store, host, _ := newRefreshFixture(25)
	for pass := 1; pass <= 13; pass++ {
		report, err := service.RefreshPending(context.Background(), 2)
		if err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		if report.Refreshed > 2 {
			t.Fatalf("pass %d read %d purchases above its limit", pass, report.Refreshed)
		}
		if slices.Contains(host.reads, "p99") {
			if store.purchases[len(store.purchases)-1].State != "active" {
				t.Fatal("paid purchase was read but not settled")
			}
			return
		}
	}
	t.Fatalf("paid purchase was never read; reads=%v", host.reads)
}

// TestNativeRefreshBacksOffRepeatedReads keeps an abandoned purchase from being read every pass.
// Reads wait 30 seconds, then one minute, then two, so a clock that has not moved defers them.
func TestNativeRefreshBacksOffRepeatedReads(t *testing.T) {
	service, store, host, clock := newRefreshFixture(1)
	store.purchases = store.purchases[:1]
	for _, step := range []struct {
		advance time.Duration
		reads   int
	}{{0, 1}, {0, 1}, {29 * time.Second, 1}, {time.Second, 2}, {59 * time.Second, 2}, {time.Second, 3}, {2 * time.Minute, 4}} {
		*clock = clock.Add(step.advance)
		report, err := service.RefreshPending(context.Background(), 5)
		if err != nil {
			t.Fatal(err)
		}
		if len(host.reads) != step.reads {
			t.Fatalf("after %s: reads=%d want %d (report %+v)", step.advance, len(host.reads), step.reads, report)
		}
	}
	if got := nativeRefreshDelay(20); got != nativeRefreshMaxDelay {
		t.Fatalf("backoff exceeded its ceiling: %s", got)
	}
}

// TestNativeRefreshReportsFailuresAndContinues keeps every failure with its purchase
// and still reads the remaining purchases; a failing listing is reported as well.
func TestNativeRefreshReportsFailuresAndContinues(t *testing.T) {
	service, store, host, _ := newRefreshFixture(3)
	host.failed["p01"] = true
	report, err := service.RefreshPending(context.Background(), 10)
	if err == nil || len(report.Failures) != 1 || report.Failures[0].PurchaseID != "p01" ||
		report.Failures[0].Provider != "nowpayments" || report.Failures[0].Reads != 1 || report.Refreshed != 3 {
		t.Fatalf("failure was not isolated: report=%+v err=%v", report, err)
	}
	store.listErr = errors.New("database unavailable")
	report, err = service.RefreshPending(context.Background(), 10)
	if !errors.Is(err, store.listErr) || len(report.Failures) != 1 || report.Failures[0].PurchaseID != "" {
		t.Fatalf("listing failure was not reported: report=%+v err=%v", report, err)
	}
	if _, err := service.RefreshPending(context.Background(), 0); !errors.Is(err, ErrNativePurchaseConflict) {
		t.Fatalf("unbounded limit admitted: %v", err)
	}
}

// TestNativeRefreshStopsBeforeOutlivingDeadline resumes at the same purchase in the
// next pass instead of starting a read the caller could not wait for.
func TestNativeRefreshStopsBeforeOutlivingDeadline(t *testing.T) {
	service, _, host, _ := newRefreshFixture(2)
	short, cancel := context.WithTimeout(context.Background(), NativeRefreshCallBudget/2)
	defer cancel()
	report, err := service.RefreshPending(short, 5)
	if err != nil || len(host.reads) != 0 || report.Scanned != 0 {
		t.Fatalf("read started without enough budget: report=%+v reads=%v err=%v", report, host.reads, err)
	}
	if _, err := service.RefreshPending(context.Background(), 5); err != nil || !slices.Equal(host.reads, []string{"p00", "p01", "p99"}) {
		t.Fatalf("pass did not resume at the first unread purchase: reads=%v err=%v", host.reads, err)
	}
}

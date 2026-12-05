package sharedbilling

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type fakeOutboxStore struct {
	items      []OutboxItem
	delivered  []string
	dispatched []string
	retries    []retryCall
	held       []string
	claimErr   error
	updateErr  error
	claimCalls int
	claimLimit int
	lease      time.Duration
	maxAge     time.Duration
}

type retryCall struct {
	id     string
	delay  time.Duration
	reason string
}

type fakeUsageSink struct {
	result *IngestResult
	err    error
	events []UsageEvent
}

type fakeDeliveryError struct {
	retryable bool
	unknown   bool
}

func (s *fakeUsageSink) IngestUsage(_ context.Context, event UsageEvent) (*IngestResult, error) {
	s.events = append(s.events, event)
	return s.result, s.err
}

func (e fakeDeliveryError) Error() string { return "fake delivery error" }
func (e fakeDeliveryError) DeliveryDisposition() (bool, bool) {
	return e.retryable, e.unknown
}

func (s *fakeOutboxStore) Claim(_ context.Context, limit int, lease time.Duration) ([]OutboxItem, error) {
	s.claimCalls++
	s.claimLimit = limit
	s.lease = lease
	if s.claimErr != nil {
		return nil, s.claimErr
	}
	return s.items, nil
}

func (s *fakeOutboxStore) MarkDispatchStarted(_ context.Context, item OutboxItem, _ time.Duration, maxAge time.Duration) error {
	s.maxAge = maxAge
	if s.updateErr != nil {
		return s.updateErr
	}
	s.dispatched = append(s.dispatched, item.ID)
	return nil
}

func (s *fakeOutboxStore) MarkDelivered(_ context.Context, item OutboxItem) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.delivered = append(s.delivered, item.ID)
	return nil
}

func (s *fakeOutboxStore) ScheduleRetry(_ context.Context, item OutboxItem, delay time.Duration, reason string) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.retries = append(s.retries, retryCall{id: item.ID, delay: delay, reason: reason})
	return nil
}

func (s *fakeOutboxStore) MarkHeld(_ context.Context, item OutboxItem, _ string) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.held = append(s.held, item.ID)
	return nil
}

func validOutboxItem(id string, attempts int) OutboxItem {
	return OutboxItem{
		ID:       id,
		Attempts: attempts,
		Event: UsageEvent{
			SchemaVersion:      UsageEventSchemaVersion,
			BillingAccountRef:  "billing-account-42",
			ProductID:          "gettok",
			ResourceID:         "tokens",
			EventID:            "evt-stable",
			EventName:          "ai_tokens",
			ExternalCustomerID: "customer-1",
			Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		},
	}
}

func TestDispatcherMarksAcceptedEventDelivered(t *testing.T) {
	store := &fakeOutboxStore{items: []OutboxItem{validOutboxItem("row-1", 1)}}
	sink := &fakeUsageSink{result: &IngestResult{EventID: "evt-stable", Accepted: true}}
	dispatcher := &Dispatcher{Store: store, Sink: sink}

	processed, err := dispatcher.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 || len(store.delivered) != 1 || store.delivered[0] != "row-1" {
		t.Fatalf("unexpected dispatch result: processed=%d delivered=%v", processed, store.delivered)
	}
	if len(store.dispatched) != 1 || store.dispatched[0] != "row-1" {
		t.Fatalf("dispatch marker missing: %v", store.dispatched)
	}
	if len(sink.events) != 1 || sink.events[0].EventID != "evt-stable" {
		t.Fatalf("event identity changed: %+v", sink.events)
	}
	if store.claimLimit != 50 || store.lease != 30*time.Second {
		t.Fatalf("unexpected defaults: limit=%d lease=%s", store.claimLimit, store.lease)
	}
}

// TestDispatcherDoesNotSendAfterDatabaseAgeRecheck covers an event that was
// eligible at claim time but expired while earlier items occupied the batch.
func TestDispatcherDoesNotSendAfterDatabaseAgeRecheck(t *testing.T) {
	item := validOutboxItem("42", 1)
	item.CreatedAt = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	item.ClaimedAt = item.CreatedAt.Add(time.Minute)
	store := &fakeOutboxStore{items: []OutboxItem{item}, updateErr: ErrOutboxDeliveryExpired}
	sink := &fakeUsageSink{}
	dispatcher := Dispatcher{Store: store, Sink: sink, Config: DispatcherConfig{MaxDeliveryAge: time.Hour}}
	count, err := dispatcher.RunOnce(context.Background())
	if err != nil || count != 1 || len(sink.events) != 0 || store.maxAge != time.Hour {
		t.Fatalf("expired dispatch: count=%d error=%v events=%d maxAge=%v", count, err, len(sink.events), store.maxAge)
	}
}

func TestDispatcherDoesNotCallProviderWhenDispatchMarkerFails(t *testing.T) {
	store := &fakeOutboxStore{items: []OutboxItem{validOutboxItem("row-marker-failure", 1)}, updateErr: errors.New("database unavailable")}
	sink := &fakeUsageSink{result: &IngestResult{EventID: "evt-stable", Accepted: true}}
	dispatcher := &Dispatcher{Store: store, Sink: sink}

	processed, err := dispatcher.RunOnce(context.Background())
	if err == nil || processed != 1 {
		t.Fatalf("RunOnce = (%d, %v), want one processed item and marker error", processed, err)
	}
	if len(sink.events) != 0 || len(store.delivered) != 0 {
		t.Fatalf("provider was called before durable dispatch marker: events=%d delivered=%v", len(sink.events), store.delivered)
	}
}

func TestDispatcherRetriesAmbiguousDeliveryWithSameEventOnlyWhenProviderDedupIsQualified(t *testing.T) {
	item := validOutboxItem("row-1", 2)
	item.CreatedAt = time.Now().Add(-time.Minute)
	item.ClaimedAt = time.Now()
	store := &fakeOutboxStore{items: []OutboxItem{item}}
	sink := &fakeUsageSink{err: fakeDeliveryError{retryable: true, unknown: true}}
	dispatcher := &Dispatcher{
		Store: store,
		Sink:  sink,
		Config: DispatcherConfig{
			InitialBackoff:           time.Second,
			MaxBackoff:               10 * time.Second,
			MaxDeliveryAge:           time.Hour,
			ProviderDeduplicationTTL: 24 * time.Hour,
			AllowAmbiguousRetry:      true,
		},
	}

	processed, err := dispatcher.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 || len(store.retries) != 1 {
		t.Fatalf("unexpected first retry schedule: %+v", store.retries)
	}
	firstDelay := store.retries[0].delay
	if firstDelay < time.Second || firstDelay >= 2*time.Second {
		t.Fatalf("first retry delay = %s, want stable equal jitter in [1s,2s)", firstDelay)
	}
	processed, err = dispatcher.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 || len(store.retries) != 2 || store.retries[1].delay != firstDelay {
		t.Fatalf("retry schedule changed across workers for the same event/attempt: first=%s second=%+v", firstDelay, store.retries)
	}
	if len(sink.events) != 2 || sink.events[0].EventID != "evt-stable" || !reflect.DeepEqual(sink.events[0], sink.events[1]) {
		t.Fatalf("ambiguous retry changed event identity or immutable payload: %+v", sink.events)
	}
}

func TestRetryDelayUsesStablePerEventJitter(t *testing.T) {
	first := retryDelay(time.Second, 10*time.Second, 2, "evt-a")
	retry := retryDelay(time.Second, 10*time.Second, 2, "evt-a")
	other := retryDelay(time.Second, 10*time.Second, 2, "evt-b")

	if first < time.Second || first >= 2*time.Second {
		t.Fatalf("first delay = %s, want equal jitter in [1s,2s)", first)
	}
	if retry != first {
		t.Fatalf("same event/attempt changed delay across workers: first=%s retry=%s", first, retry)
	}
	if other < time.Second || other >= 2*time.Second {
		t.Fatalf("other event delay = %s, want equal jitter in [1s,2s)", other)
	}
	if other == first {
		t.Fatalf("different events synchronized on the same retry delay: %s", first)
	}
}

func TestDispatcherHoldsAmbiguousDeliveryWithoutQualifiedProviderDedup(t *testing.T) {
	item := validOutboxItem("row-ambiguous-unqualified", 1)
	item.CreatedAt = time.Now().Add(-time.Minute)
	item.ClaimedAt = time.Now()
	store := &fakeOutboxStore{items: []OutboxItem{item}}
	sink := &fakeUsageSink{err: fakeDeliveryError{retryable: true, unknown: true}}
	config := DispatcherConfig{MaxDeliveryAge: time.Hour}
	dispatcher := &Dispatcher{
		Store:  store,
		Sink:   sink,
		Config: config,
	}

	if _, err := dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.held) != 1 || store.held[0] != item.ID || len(store.retries) != 0 {
		t.Fatalf("ambiguous event retried without provider dedup qualification: held=%v retries=%v", store.held, store.retries)
	}
}

func TestDispatcherRejectsAmbiguousRetryWithoutQualifiedReplayHorizon(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config DispatcherConfig
	}{
		{
			name:   "missing maximum age",
			config: DispatcherConfig{AllowAmbiguousRetry: true, ProviderDeduplicationTTL: 24 * time.Hour},
		},
		{
			name:   "missing provider deduplication TTL",
			config: DispatcherConfig{AllowAmbiguousRetry: true, MaxDeliveryAge: time.Hour},
		},
		{
			name:   "maximum age equals provider TTL",
			config: DispatcherConfig{AllowAmbiguousRetry: true, MaxDeliveryAge: 24 * time.Hour, ProviderDeduplicationTTL: 24 * time.Hour},
		},
		{
			name:   "maximum age exceeds provider TTL",
			config: DispatcherConfig{AllowAmbiguousRetry: true, MaxDeliveryAge: 48 * time.Hour, ProviderDeduplicationTTL: 24 * time.Hour},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeOutboxStore{items: []OutboxItem{validOutboxItem("row-ambiguous-unbounded", 1)}}
			sink := &fakeUsageSink{err: fakeDeliveryError{retryable: true, unknown: true}}
			dispatcher := &Dispatcher{Store: store, Sink: sink, Config: tc.config}

			if _, err := dispatcher.RunOnce(context.Background()); err == nil {
				t.Fatal("ambiguous retry configuration was accepted without a strictly bounded provider deduplication horizon")
			}
			if store.claimCalls != 0 || len(sink.events) != 0 || len(store.retries) != 0 || len(store.held) != 0 {
				t.Fatalf("misconfigured dispatcher performed outbox work: claims=%d events=%v retries=%v held=%v", store.claimCalls, sink.events, store.retries, store.held)
			}
		})
	}
}

func TestDispatcherStillRetriesExplicitTransientRejection(t *testing.T) {
	store := &fakeOutboxStore{items: []OutboxItem{validOutboxItem("row-rejected-429", 1)}}
	sink := &fakeUsageSink{err: fakeDeliveryError{retryable: true, unknown: false}}
	dispatcher := &Dispatcher{Store: store, Sink: sink}

	if _, err := dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.retries) != 1 || len(store.held) != 0 {
		t.Fatalf("explicit transient rejection was not retried: retries=%v held=%v", store.retries, store.held)
	}
}

func TestDispatcherHoldsPermanentAndExhaustedFailures(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attempts int
		err      error
	}{
		{name: "permanent", attempts: 1, err: fakeDeliveryError{}},
		{name: "exhausted", attempts: 10, err: fakeDeliveryError{retryable: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeOutboxStore{items: []OutboxItem{validOutboxItem("row-1", tc.attempts)}}
			sink := &fakeUsageSink{err: tc.err}
			dispatcher := &Dispatcher{Store: store, Sink: sink}

			if _, err := dispatcher.RunOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(store.held) != 1 || store.held[0] != "row-1" || len(store.retries) != 0 {
				t.Fatalf("unexpected held/retry state: held=%v retries=%v", store.held, store.retries)
			}
		})
	}
}

func TestDispatcherHoldsInvalidEventsWithoutSending(t *testing.T) {
	item := validOutboxItem("row-1", 1)
	item.Event.EventID = ""
	store := &fakeOutboxStore{items: []OutboxItem{item}}
	sink := &fakeUsageSink{}
	dispatcher := &Dispatcher{Store: store, Sink: sink}

	if _, err := dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.held) != 1 || len(sink.events) != 0 {
		t.Fatalf("invalid event was sent: held=%v sent=%d", store.held, len(sink.events))
	}
}

func TestDispatcherRejectsNegativeMaxDeliveryAge(t *testing.T) {
	dispatcher := &Dispatcher{
		Store:  &fakeOutboxStore{},
		Sink:   &fakeUsageSink{},
		Config: DispatcherConfig{MaxDeliveryAge: -time.Second},
	}
	if _, err := dispatcher.RunOnce(context.Background()); err == nil {
		t.Fatal("expected negative maximum delivery age to be rejected")
	}
}

func TestDispatcherHoldsEventsBeyondConfiguredDeliveryAge(t *testing.T) {
	item := validOutboxItem("row-expired-dedup-window", 2)
	item.CreatedAt = time.Now().Add(-2 * time.Hour)
	item.ClaimedAt = time.Now()
	store := &fakeOutboxStore{items: []OutboxItem{item}}
	sink := &fakeUsageSink{result: &IngestResult{EventID: item.Event.EventID, Accepted: true}}
	dispatcher := &Dispatcher{
		Store: store,
		Sink:  sink,
		Config: DispatcherConfig{
			MaxDeliveryAge: time.Hour,
		},
	}

	if _, err := dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.held) != 1 || store.held[0] != item.ID || len(sink.events) != 0 || len(store.delivered) != 0 {
		t.Fatalf("expired event was replayed instead of held: held=%v sent=%d delivered=%v", store.held, len(sink.events), store.delivered)
	}
}

func TestDispatcherUsesDatabaseTimestampsForReplayAge(t *testing.T) {
	item := validOutboxItem("row-database-clock", 1)
	// Simulate a worker clock behind the database clock. The database-derived
	// age must still hold an event that exceeded the configured replay horizon.
	item.CreatedAt = time.Now().Add(time.Hour)
	item.ClaimedAt = item.CreatedAt.Add(2 * time.Hour)
	store := &fakeOutboxStore{items: []OutboxItem{item}}
	sink := &fakeUsageSink{result: &IngestResult{EventID: item.Event.EventID, Accepted: true}}
	dispatcher := &Dispatcher{
		Store: store,
		Sink:  sink,
		Config: DispatcherConfig{
			MaxDeliveryAge: time.Hour,
		},
	}

	if _, err := dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.held) != 1 || store.held[0] != item.ID || len(sink.events) != 0 {
		t.Fatalf("database-expired event was replayed: held=%v sent=%d", store.held, len(sink.events))
	}
}

func TestDispatcherHoldsEventsWithoutDurableReplayTimestamps(t *testing.T) {
	item := validOutboxItem("row-missing-replay-timestamps", 1)
	store := &fakeOutboxStore{items: []OutboxItem{item}}
	sink := &fakeUsageSink{result: &IngestResult{EventID: item.Event.EventID, Accepted: true}}
	dispatcher := &Dispatcher{
		Store: store,
		Sink:  sink,
		Config: DispatcherConfig{
			MaxDeliveryAge: time.Hour,
		},
	}

	if _, err := dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.held) != 1 || store.held[0] != item.ID || len(sink.events) != 0 {
		t.Fatalf("event without durable replay timestamps was sent: held=%v sent=%d", store.held, len(sink.events))
	}
}

func TestDispatcherHoldsUnsupportedEventSchemaWithoutSending(t *testing.T) {
	item := validOutboxItem("row-future-schema", 1)
	item.Event.SchemaVersion = UsageEventSchemaVersion + 1
	store := &fakeOutboxStore{items: []OutboxItem{item}}
	sink := &fakeUsageSink{}
	dispatcher := &Dispatcher{Store: store, Sink: sink}

	if _, err := dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.held) != 1 || store.held[0] != item.ID || len(sink.events) != 0 {
		t.Fatalf("unsupported schema was not held safely: held=%v sent=%d", store.held, len(sink.events))
	}
}

func TestDispatcherReturnsStoreFailures(t *testing.T) {
	store := &fakeOutboxStore{claimErr: errors.New("database unavailable")}
	dispatcher := &Dispatcher{Store: store, Sink: &fakeUsageSink{}}
	if _, err := dispatcher.RunOnce(context.Background()); err == nil {
		t.Fatal("expected claim failure")
	}
}

func TestDispatcherHoldsLeaseClaimedBeyondMaxAttemptsWithoutSending(t *testing.T) {
	store := &fakeOutboxStore{items: []OutboxItem{validOutboxItem("row-1", 11)}}
	sink := &fakeUsageSink{}
	dispatcher := &Dispatcher{
		Store:  store,
		Sink:   sink,
		Config: DispatcherConfig{MaxAttempts: 10},
	}

	processed, err := dispatcher.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if processed != 1 || len(sink.events) != 0 {
		t.Fatalf("exhausted lease was sent: processed=%d sent=%d", processed, len(sink.events))
	}
	if len(store.held) != 1 || store.held[0] != "row-1" {
		t.Fatalf("exhausted lease was not held: %v", store.held)
	}
}

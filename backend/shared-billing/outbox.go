package sharedbilling

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// ErrUsageEventNotAccepted indicates that the sink did not confirm acceptance of the exact event ID.
var (
	// ErrUsageEventNotAccepted indicates that the sink did not confirm acceptance of the exact event ID.
	ErrUsageEventNotAccepted = errors.New("sharedbilling: usage event was not accepted")
	// ErrOutboxLeaseLost indicates that a newer worker lease superseded this item.
	ErrOutboxLeaseLost = errors.New("sharedbilling: usage outbox lease was lost")
	// ErrOutboxDeliveryExpired means the store held an event at the database-time
	// dispatch barrier because its configured delivery horizon had expired.
	ErrOutboxDeliveryExpired = errors.New("sharedbilling: usage delivery horizon expired")
)

// OutboxItem is a leased immutable usage event. Attempts is the number of
// delivery attempts including the current lease.
type OutboxItem struct {
	ID       string
	Event    UsageEvent
	Attempts int
	// CreatedAt and ClaimedAt are database timestamps. Their difference enforces
	// provider replay horizons without relying on worker-host clock synchronization.
	CreatedAt time.Time
	ClaimedAt time.Time
}

// OutboxStore is implemented by the product's durable database layer.
// Claim may reclaim expired pre-dispatch leases. Once MarkDispatchStarted commits,
// an expired lease must never be automatically reclaimed: the provider may have
// accepted the mutation even if the worker crashed before recording its response.
type OutboxStore interface {
	Claim(context.Context, int, time.Duration) ([]OutboxItem, error)
	// MarkDispatchStarted rechecks maxAge using database time immediately before
	// permitting the send. Expired events become held and return
	// ErrOutboxDeliveryExpired; zero maxAge disables only the age constraint.
	MarkDispatchStarted(context.Context, OutboxItem, time.Duration, time.Duration) error
	MarkDelivered(context.Context, OutboxItem) error
	ScheduleRetry(context.Context, OutboxItem, time.Duration, string) error
	MarkHeld(context.Context, OutboxItem, string) error
}

// ClassifiedDeliveryError lets a provider adapter communicate whether an
// error is retryable and whether the provider may already have accepted it.
type ClassifiedDeliveryError interface {
	error
	DeliveryDisposition() (retryable bool, outcomeUnknown bool)
}

// DispatcherConfig controls bounded outbox delivery.
type DispatcherConfig struct {
	BatchSize      int
	LeaseDuration  time.Duration
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// MaxDeliveryAge is a host-approved replay-age bound, not a provider guarantee.
	// Configure it only after qualifying the exact provider deployment; older
	// rows are held for reconciliation rather than automatically replayed.
	MaxDeliveryAge time.Duration
	// ProviderDeduplicationTTL is the exact qualified event-ID deduplication
	// horizon for the configured provider endpoint and deployment. It is required
	// when AllowAmbiguousRetry is true; the dispatcher enforces MaxDeliveryAge < TTL.
	ProviderDeduplicationTTL time.Duration
	// AllowAmbiguousRetry must be enabled only after proving that the exact provider
	// deployment has event-ID deduplication enabled for this endpoint and qualifying
	// its lock-failure/outage and downstream reconciliation behavior. It also requires
	// a positive MaxDeliveryAge strictly below ProviderDeduplicationTTL. Without
	// these qualifications, ambiguous outcomes are held for reconciliation.
	AllowAmbiguousRetry bool
}

// Dispatcher performs bounded outbox delivery. Ambiguous outcomes are held
// unless provider deduplication, its failure semantics and a bounded replay
// horizon are explicitly qualified. It never creates a new event identity or
// retries inside the HTTP client.
type Dispatcher struct {
	Store  OutboxStore
	Sink   UsageSink
	Config DispatcherConfig
}

// RunOnce claims and attempts one bounded batch of eligible usage events.
func (d *Dispatcher) RunOnce(ctx context.Context) (int, error) {
	if d == nil || d.Store == nil || d.Sink == nil {
		return 0, errors.New("sharedbilling: dispatcher requires an outbox store and usage sink")
	}
	cfg := d.Config
	if cfg.MaxDeliveryAge < 0 {
		return 0, errors.New("sharedbilling: maximum delivery age cannot be negative")
	}
	if cfg.AllowAmbiguousRetry {
		if cfg.MaxDeliveryAge <= 0 {
			return 0, errors.New("sharedbilling: ambiguous retry requires a positive maximum delivery age")
		}
		if cfg.ProviderDeduplicationTTL <= 0 {
			return 0, errors.New("sharedbilling: ambiguous retry requires a qualified provider deduplication TTL")
		}
		if cfg.MaxDeliveryAge >= cfg.ProviderDeduplicationTTL {
			return 0, errors.New("sharedbilling: maximum delivery age must be below provider deduplication TTL")
		}
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 50
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = 30 * time.Second
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 10
	}
	if cfg.InitialBackoff <= 0 {
		cfg.InitialBackoff = time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 5 * time.Minute
	}

	items, err := d.Store.Claim(ctx, cfg.BatchSize, cfg.LeaseDuration)
	if err != nil {
		return 0, fmt.Errorf("sharedbilling: claim usage outbox: %w", err)
	}
	processed := 0
	var failures []error
	for _, item := range items {
		processed++
		if item.Attempts > cfg.MaxAttempts {
			if holdErr := d.Store.MarkHeld(ctx, item, "maximum delivery attempts exhausted"); holdErr != nil {
				failures = append(failures, fmt.Errorf("hold exhausted usage event %s: %w", item.ID, holdErr))
			}
			continue
		}
		if err := item.Event.Validate(); err != nil {
			if holdErr := d.Store.MarkHeld(ctx, item, err.Error()); holdErr != nil {
				failures = append(failures, fmt.Errorf("hold invalid usage event %s: %w", item.ID, holdErr))
			}
			continue
		}
		if cfg.MaxDeliveryAge > 0 {
			if item.CreatedAt.IsZero() || item.ClaimedAt.IsZero() {
				if holdErr := d.Store.MarkHeld(ctx, item, "cannot establish replay age from durable timestamps; reconcile before replay"); holdErr != nil {
					failures = append(failures, fmt.Errorf("hold usage event %s without replay timestamps: %w", item.ID, holdErr))
				}
				continue
			}
			age := item.ClaimedAt.Sub(item.CreatedAt)
			if age < 0 {
				if holdErr := d.Store.MarkHeld(ctx, item, "invalid replay timestamps; reconcile before replay"); holdErr != nil {
					failures = append(failures, fmt.Errorf("hold usage event %s with invalid replay timestamps: %w", item.ID, holdErr))
				}
				continue
			}
			if age > cfg.MaxDeliveryAge {
				if holdErr := d.Store.MarkHeld(ctx, item, "maximum configured delivery age exceeded; reconcile before replay"); holdErr != nil {
					failures = append(failures, fmt.Errorf("hold expired usage event %s: %w", item.ID, holdErr))
				}
				continue
			}
		}

		if err := d.Store.MarkDispatchStarted(ctx, item, cfg.LeaseDuration, cfg.MaxDeliveryAge); err != nil {
			if errors.Is(err, ErrOutboxDeliveryExpired) {
				continue
			}
			failures = append(failures, fmt.Errorf("mark usage event %s dispatch started: %w", item.ID, err))
			continue
		}

		result, deliveryErr := d.Sink.IngestUsage(ctx, item.Event)
		if deliveryErr == nil {
			if result == nil || !result.Accepted || result.EventID != item.Event.EventID {
				deliveryErr = ErrUsageEventNotAccepted
			} else {
				if err := d.Store.MarkDelivered(ctx, item); err != nil {
					failures = append(failures, fmt.Errorf("mark usage event %s delivered: %w", item.ID, err))
				}
				continue
			}
		}

		var classified ClassifiedDeliveryError
		retryable, outcomeUnknown := false, false
		if errors.As(deliveryErr, &classified) {
			retryable, outcomeUnknown = classified.DeliveryDisposition()
		}
		shouldRetry := retryable && !outcomeUnknown
		if outcomeUnknown {
			shouldRetry = cfg.AllowAmbiguousRetry && cfg.MaxDeliveryAge > 0
		}
		if shouldRetry && item.Attempts < cfg.MaxAttempts {
			delay := retryDelay(cfg.InitialBackoff, cfg.MaxBackoff, item.Attempts, item.Event.EventID)
			if err := d.Store.ScheduleRetry(ctx, item, delay, deliveryErr.Error()); err != nil {
				failures = append(failures, fmt.Errorf("schedule usage event %s retry: %w", item.ID, err))
			}
			continue
		}
		if err := d.Store.MarkHeld(ctx, item, deliveryErr.Error()); err != nil {
			failures = append(failures, fmt.Errorf("hold usage event %s: %w", item.ID, err))
		}
	}
	return processed, errors.Join(failures...)
}

// retryDelay applies equal jitter to the exponential cap. The jitter is stable
// for an event/attempt pair, so retries spread across events without making a
// single event's retry schedule change across workers or process restarts.
func retryDelay(initial, maximum time.Duration, attempts int, eventID string) time.Duration {
	if initial <= 0 || maximum <= 0 {
		return 0
	}
	delay := initial
	for i := 1; i < attempts; i++ {
		if delay >= maximum/2 {
			delay = maximum
			break
		}
		delay *= 2
	}
	if delay > maximum {
		delay = maximum
	}
	if delay <= time.Nanosecond {
		return delay
	}

	var attempt [8]byte
	binary.BigEndian.PutUint64(attempt[:], uint64(attempts))
	identity := make([]byte, 0, len(eventID)+1+len(attempt))
	identity = append(identity, eventID...)
	identity = append(identity, 0)
	identity = append(identity, attempt[:]...)
	sum := sha256.Sum256(identity)

	capNanos := int64(delay)
	minimum := capNanos / 2
	span := capNanos - minimum
	jitter := binary.BigEndian.Uint64(sum[:8]) % uint64(span)
	return time.Duration(minimum + int64(jitter))
}

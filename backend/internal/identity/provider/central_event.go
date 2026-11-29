package provider

import (
	"context"
	"crypto/tls"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_event.go binds ordinary lifecycle delivery to one preprovisioned
// durable recipient. The authenticated broker connection and exact subject,
// stream and consumer configuration establish transport scope; generated wire
// facts are validated separately before the application can persist a receipt.
// This adapter has no permission or API for creating streams or consumers.
//
// Each pull requests one bounded message and joins its response channel before
// reconciliation begins. The application commits its inbox floor and current
// projection before this adapter sends a confirmed acknowledgement. A failed
// acknowledgement leaves the already applied receipt intact, so redelivery
// needs no fresh status. Cancellation stops network work under the same owner;
// the lifecycle joins calls before closing this adapter's broker connection.

const (
	// Broker operations are finite independently of any request or process owner.
	// The delivery bound includes pull, credential, status and persistence work.
	centralEventPullTimeout       = 2 * time.Second
	centralEventCallTimeout       = 20 * time.Second
	centralEventBrokerTimeout     = 3 * time.Second
	centralEventMaximumWireBytes  = 4096
	centralEventMaximumBatchBytes = 16384
)

// CentralEventSubscriber owns one scoped connection and an existing durable consumer.
type CentralEventSubscriber struct {
	connection  *nats.Conn                     // exclusively owned broker transport
	consumer    jetstream.Consumer             // preprovisioned durable recipient handle
	application *identity.CentralEventConsumer // local receipt and reconciliation owner
	options     CentralEventBrokerOptions      // trusted immutable recipient configuration
	closed      chan struct{}                  // observes the final connection callback
	failed      atomic.Bool                    // retains asynchronous broker permission failures
}

// OpenCentralEventSubscriber authenticates one configured broker connection and
// reads its existing stream and durable consumer. It refuses broad subjects,
// memory-only storage and unbounded acknowledgement settings before delivery.
// No infrastructure is created or changed by this product credential.
//
// Failed startup closes the acquired connection before returning. A successful
// caller owns all subsequent operations and calls Close after joining them;
// reconnecting after a broker outage requires constructing another adapter.
// This keeps connection replacement outside a partially completed receipt and
// preserves the same durable consumer identity through reconstruction.
func OpenCentralEventSubscriber(ctx context.Context, options CentralEventBrokerOptions, application *identity.CentralEventConsumer) (*CentralEventSubscriber, error) {
	if options.Validate() != nil || application == nil {
		return nil, identity.ErrCentralEvidenceInvalid
	}
	if ctx.Err() != nil {
		return nil, identity.ErrCentralUnavailable
	}
	subscriber := &CentralEventSubscriber{options: options, application: application, closed: make(chan struct{})}
	settings := []nats.Option{
		nats.UserInfo(options.User, options.Password), nats.Timeout(centralEventBrokerTimeout),
		nats.NoReconnect(), nats.IgnoreDiscoveredServers(), nats.FlusherTimeout(centralEventBrokerTimeout),
		nats.CustomInboxPrefix("_INBOX.identity.consumer." + options.ConsumerID),
		nats.PingInterval(5 * time.Second), nats.MaxPingsOutstanding(2),
		nats.ClosedHandler(func(*nats.Conn) { close(subscriber.closed) }),
		nats.ErrorHandler(func(*nats.Conn, *nats.Subscription, error) { subscriber.failed.Store(true) }),
	}
	if !options.TestLoopback {
		settings = append(settings, nats.Secure(&tls.Config{MinVersion: tls.VersionTLS12}))
	}
	connection, err := nats.Connect(options.ServerURL, settings...)
	if err != nil {
		return nil, identity.ErrCentralUnavailable
	}
	subscriber.connection = connection
	if err := subscriber.bind(ctx); err != nil {
		// Startup already acquired transport ownership. Close and join callbacks
		// under a separate finite cleanup bound even when the startup context expired.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), centralEventBrokerTimeout)
		defer cancel()
		_ = subscriber.Close(cleanup)
		return nil, err
	}
	return subscriber, nil
}

// bind checks the exact persisted broker topology without mutating it. The
// message and request limits are protocol resource bounds; stream retention and
// exhausted-delivery repair remain deployment-owned operations, never local erasure.
func (s *CentralEventSubscriber) bind(ctx context.Context) error {
	bounded, cancel := context.WithTimeout(ctx, centralEventBrokerTimeout)
	defer cancel()
	broker, err := jetstream.New(s.connection)
	if err != nil {
		return identity.ErrCentralUnavailable
	}
	stream, err := broker.Stream(bounded, s.options.Stream)
	if err != nil {
		return identity.ErrCentralUnavailable
	}
	info := stream.CachedInfo()
	if info == nil || info.Config.Name != s.options.Stream || info.Config.Storage != jetstream.FileStorage || info.Config.NoAck ||
		len(info.Config.Subjects) != 1 || info.Config.Subjects[0] != s.options.subject() ||
		info.Config.MaxMsgSize <= 0 || info.Config.MaxMsgSize > centralEventMaximumBatchBytes/2 ||
		info.Config.MaxBytes <= 0 || info.Config.Discard != jetstream.DiscardNew {
		return identity.ErrCentralEvidenceInvalid
	}
	consumer, err := broker.Consumer(bounded, s.options.Stream, s.options.Durable)
	if err != nil {
		return identity.ErrCentralUnavailable
	}
	current := consumer.CachedInfo()
	if current == nil || current.Stream != s.options.Stream || current.Name != s.options.Durable {
		return identity.ErrCentralEvidenceInvalid
	}
	configuration := current.Config
	if configuration.Durable != s.options.Durable || configuration.AckPolicy != jetstream.AckExplicitPolicy ||
		configuration.FilterSubject != s.options.subject() || len(configuration.FilterSubjects) != 0 ||
		configuration.MemoryStorage || configuration.HeadersOnly || configuration.AckWait <= 0 ||
		configuration.MaxDeliver <= 0 || configuration.MaxAckPending <= 0 || configuration.InactiveThreshold != 0 ||
		configuration.MaxRequestBatch <= 0 || configuration.MaxRequestMaxBytes < centralEventMaximumBatchBytes ||
		configuration.MaxRequestExpires < centralEventPullTimeout {
		return identity.ErrCentralEvidenceInvalid
	}
	s.consumer = consumer
	return nil
}

// ConsumeNext completes at most one existing broker message and waits for its
// acknowledgement reply. False without error means the bounded pull was empty.
// Any error leaves completion unconfirmed to this caller; an uncertain ACK reply
// does not prove the broker left the message unacknowledged.
//
// The application owns durable receipt and projection transactions. This method
// validates authenticated transport scope before calling it and acknowledges
// only after it returns successfully. The pull channel is fully joined before
// returning, and the same caller cancellation bounds reconciliation and ACK.
// A retained applied duplicate therefore performs no new status request. Failed
// processing sends no acknowledgement; broker delivery exhaustion can still move
// its ACK floor, so that position alone does not prove local application.
func (s *CentralEventSubscriber) ConsumeNext(ctx context.Context) (bool, error) {
	bounded, cancel := context.WithTimeout(ctx, centralEventCallTimeout)
	defer cancel()
	if !s.Ready() || bounded.Err() != nil {
		return false, identity.ErrCentralUnavailable
	}
	message, err := s.receive(bounded)
	if err != nil || message == nil {
		return false, err
	}
	metadata, err := message.Metadata()
	if err != nil || metadata == nil || metadata.Stream != s.options.Stream || metadata.Consumer != s.options.Durable ||
		metadata.Sequence.Stream == 0 || metadata.NumDelivered == 0 || message.Subject() != s.options.subject() {
		return false, identity.ErrCentralEvidenceInvalid
	}
	event, err := centralAccountEvent(message.Data(), s.options)
	if err != nil {
		return false, err
	}
	identifiers := message.Headers().Values("Nats-Msg-Id")
	if len(identifiers) != 1 || identifiers[0] != event.EventID {
		return false, identity.ErrCentralEvidenceInvalid
	}
	if err := s.application.ConsumeAccountEvent(bounded, event); err != nil {
		return false, err
	}
	// Durable local completion precedes the confirmed broker acknowledgement. A
	// missing reply cannot undo that completion or authorize another status lease.
	acknowledgement, release := context.WithTimeout(bounded, centralEventBrokerTimeout)
	defer release()
	if acknowledgement.Err() != nil || message.DoubleAck(acknowledgement) != nil {
		return false, identity.ErrCentralUnavailable
	}
	return true, nil
}

// receive joins one bounded pull before returning its message or failure. The
// library closes this channel when its context finishes, so cancellation cannot
// leave a delivery subscription or response timer owned by a returned call.
func (s *CentralEventSubscriber) receive(ctx context.Context) (jetstream.Msg, error) {
	bounded, cancel := context.WithTimeout(ctx, centralEventPullTimeout)
	defer cancel()
	batch, err := s.consumer.Fetch(1, jetstream.FetchContext(bounded), jetstream.FetchMaxBytes(centralEventMaximumBatchBytes))
	if err != nil {
		return nil, identity.ErrCentralUnavailable
	}
	var message jetstream.Msg
	count := 0
	for next := range batch.Messages() {
		count++
		message = next
	}
	if count > 1 {
		return nil, identity.ErrCentralEvidenceInvalid
	}
	if batch.Error() != nil || ctx.Err() != nil || !s.Ready() {
		return nil, identity.ErrCentralUnavailable
	}
	return message, nil
}

// Ready reports whether this exact connection still admits scoped broker operations.
func (s *CentralEventSubscriber) Ready() bool { return s.connection.IsConnected() && !s.failed.Load() }

// Close terminates only this connection after its owner joins in-flight calls.
// The callback barrier observes the library's final connection notification;
// an expired cleanup context reports unfinished work instead of claiming closure.
func (s *CentralEventSubscriber) Close(ctx context.Context) error {
	s.connection.Close()
	select {
	case <-s.closed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

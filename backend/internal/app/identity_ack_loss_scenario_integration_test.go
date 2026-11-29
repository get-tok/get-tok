//go:build integration && native_identity

package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// identity_ack_loss_scenario_integration_test.go owns one bounded TCP relay for the
// actual NATS client. It forwards the library's protocol bytes unchanged until
// one explicit acknowledgement follows an independently observed local commit.
// The relay then withholds that request and closes both sockets, retaining a
// positive database witness separately from the caller's transport failure.

type centralNativeEventReceipt struct {
	eventID    string    // immutable committed event identifier
	evidence   string    // exact stored event JSON
	receivedAt time.Time // original durable receipt creation
	appliedAt  time.Time // original completed projection commit
	projection string    // exact current status JSON
	updatedAt  time.Time // unchanged binding projection timestamp
}

type centralNativeAckObservation struct {
	receipt centralNativeEventReceipt // observed already committed local outcome
	err     error                     // fixed refusal before intentional loss
}

// centralNativeAckRelay retains all sockets and goroutines through final shutdown.
type centralNativeAckRelay struct {
	listener    *net.TCPListener                 // exclusively owned loopback listener
	mu          sync.Mutex                       // serializes socket admission with shutdown
	connections []net.Conn                       // all acquired forwarding socket owners
	stopping    bool                             // refuses late socket acquisition
	workers     sync.WaitGroup                   // every accepted connection and copy owner
	stopOnce    sync.Once                        // one shared socket shutdown transition
	finished    chan struct{}                    // publishes complete relay ownership release
	observed    chan centralNativeAckObservation // exact positive or refused loss witness
}

// newCentralNativeAckRelay accepts one library connection and owns its two
// forwarding directions. The callback must read committed persistence without
// creating evidence; cancellation or any parser failure cannot replace it.
//
// The original context bounds dialing and every socket. Close prevents new
// admissions, closes all already owned connections and joins the accept and copy
// goroutines before returning. No simulated NATS reply or acknowledgement is
// written: the one selected request is withheld only after positive readback.
// The caller inspects that readback independently from the client failure.
func newCentralNativeAckRelay(ctx context.Context, endpoint, stream, durable string, verify func(context.Context) (centralNativeEventReceipt, error)) (*centralNativeAckRelay, error) {
	target, err := url.Parse(endpoint)
	if err != nil || target.Scheme != "nats" || target.Hostname() != "127.0.0.1" || target.User != nil || target.Path != "" || target.RawQuery != "" || target.Fragment != "" {
		return nil, errors.New("native ACK relay requires its exact loopback broker")
	}
	deadline, bounded := ctx.Deadline()
	if !bounded || ctx.Err() != nil {
		return nil, errors.New("native ACK relay requires a live owned deadline")
	}
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		return nil, err
	}
	if err := listener.SetDeadline(deadline); err != nil {
		_ = listener.Close()
		return nil, err
	}
	relay := &centralNativeAckRelay{listener: listener, finished: make(chan struct{}), observed: make(chan centralNativeAckObservation, 1)}
	relay.workers.Go(func() {
		downstream, err := listener.Accept()
		if err != nil {
			relay.observed <- centralNativeAckObservation{err: errors.New("native ACK relay did not accept the client")}
			return
		}
		_ = listener.Close()
		if !relay.own(downstream) {
			return
		}
		defer func() { _ = downstream.Close() }()
		upstream, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.Host)
		if err != nil {
			relay.observed <- centralNativeAckObservation{err: errors.New("native ACK relay could not reach the broker")}
			_ = downstream.Close()
			return
		}
		if !relay.own(upstream) {
			_ = downstream.Close()
			return
		}
		defer func() { _ = upstream.Close() }()
		if downstream.SetDeadline(deadline) != nil || upstream.SetDeadline(deadline) != nil {
			relay.observed <- centralNativeAckObservation{err: errors.New("native ACK relay could not bind socket deadlines")}
			return
		}
		copyDone := make(chan struct{}, 2)
		relay.workers.Add(2)
		go func() {
			defer relay.workers.Done()
			defer func() { copyDone <- struct{}{} }()
			observation := centralNativeForwardUntilAck(ctx, downstream, upstream, stream, durable, verify)
			relay.observed <- observation
		}()
		go func() {
			defer relay.workers.Done()
			defer func() { copyDone <- struct{}{} }()
			_, _ = io.Copy(downstream, upstream)
		}()
		// Either completed direction ends both sockets before the second copy is
		// joined. This also turns an intentionally withheld ACK into real client loss.
		<-copyDone
		_ = downstream.Close()
		_ = upstream.Close()
		<-copyDone
	})
	return relay, nil
}

// own registers a socket before shutdown can snapshot the live connection set.
func (r *centralNativeAckRelay) own(connection net.Conn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		_ = connection.Close()
		return false
	}
	r.connections = append(r.connections, connection)
	return true
}

// address exposes only this fixture's literal loopback listener to its client.
func (r *centralNativeAckRelay) address() string { return "nats://" + r.listener.Addr().String() }

// Close stops admission before joining every acquired relay direction.
// Repeated callers share one completion signal, and an expired cleanup context
// returns unfinished ownership instead of asserting that sockets were released.
func (r *centralNativeAckRelay) Close(ctx context.Context) error {
	r.stopOnce.Do(func() {
		_ = r.listener.Close()
		r.mu.Lock()
		r.stopping = true
		for _, connection := range r.connections {
			_ = connection.Close()
		}
		r.mu.Unlock()
		go func() {
			r.workers.Wait()
			close(r.finished)
		}()
	})
	select {
	case <-r.finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// centralNativeForwardUntilAck validates only bounded frame structure and never
// constructs a NATS response. A selected acknowledgement is recognized by its
// real subject and payload; the database callback must succeed before loss.
func centralNativeForwardUntilAck(ctx context.Context, downstream, upstream net.Conn, stream, durable string, verify func(context.Context) (centralNativeEventReceipt, error)) centralNativeAckObservation {
	reader := bufio.NewReaderSize(downstream, 8192)
	for ctx.Err() == nil {
		line, err := reader.ReadSlice('\n')
		if err != nil || !bytes.HasSuffix(line, []byte("\r\n")) {
			return centralNativeAckObservation{err: errors.New("native NATS control frame ended before the selected ACK")}
		}
		line = bytes.Clone(line)
		fields := strings.Fields(string(line))
		if len(fields) == 0 {
			return centralNativeAckObservation{err: errors.New("native NATS control frame was empty")}
		}
		var payload []byte
		if fields[0] == "PUB" || fields[0] == "HPUB" {
			minimum := 3
			if fields[0] == "HPUB" {
				minimum = 4
			}
			if len(fields) != minimum && len(fields) != minimum+1 {
				return centralNativeAckObservation{err: errors.New("native NATS publish frame has an unsupported shape")}
			}
			size, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil || size < 0 || size > 16384 {
				return centralNativeAckObservation{err: errors.New("native NATS publish frame exceeded its payload bound")}
			}
			payload = make([]byte, size+2)
			if _, err := io.ReadFull(reader, payload); err != nil || !bytes.HasSuffix(payload, []byte("\r\n")) {
				return centralNativeAckObservation{err: errors.New("native NATS publish payload was incomplete")}
			}
			if fields[0] == "PUB" && strings.HasPrefix(fields[1], "$JS.ACK.") && strings.Contains(fields[1], "."+stream+"."+durable+".") && bytes.Equal(payload, []byte("+ACK\r\n")) {
				receipt, err := verify(ctx)
				if err != nil || ctx.Err() != nil {
					return centralNativeAckObservation{err: errors.New("native ACK loss lacked a committed local receipt")}
				}
				// No byte of this ACK frame reaches the broker. Returning releases
				// the joined relay owner, which destroys both real TCP connections.
				return centralNativeAckObservation{receipt: receipt}
			}
		}
		if _, err := io.Copy(upstream, bytes.NewReader(line)); err != nil {
			return centralNativeAckObservation{err: identity.ErrCentralUnavailable}
		}
		if len(payload) != 0 {
			if _, err := io.Copy(upstream, bytes.NewReader(payload)); err != nil {
				return centralNativeAckObservation{err: identity.ErrCentralUnavailable}
			}
		}
	}
	return centralNativeAckObservation{err: identity.ErrCentralUnavailable}
}

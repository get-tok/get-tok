//go:build integration && native_identity

package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/identity/authconfig"
	"github.com/TokenFlux/TokenRouter/internal/identity/provider"
)

// identity_lifecycle_scenario_integration_test.go joins the production broker adapter,
// application inbox and real status transport around the existing suspension
// operation. It loses one actual ACK request only after read-only persistence
// confirms reconciliation, then reconstructs the same durable consumer and
// proves ACK-only replay without another authority request or proof renewal.

type centralNativeEventAuthority struct {
	*provider.CentralEventStatusClient              // actual scoped status transport owner
	calls                              atomic.Int64 // observable original remote status attempts
}

type centralNativeEventComposition struct {
	subscriber *provider.CentralEventSubscriber // actual production durable transport
	authority  *centralNativeEventAuthority     // actual read-only status transport
}

// GetAccountStatus observes a call without changing its actual authority result.
func (a *centralNativeEventAuthority) GetAccountStatus(ctx context.Context, account identity.CentralAccountReference) (identity.CentralStatusEvidence, error) {
	a.calls.Add(1)
	return a.CentralEventStatusClient.GetAccountStatus(ctx, account)
}

// centralNativeEventClient constructs the production receipt/status/broker chain.
// It owns new network resources while reusing the real persisted session store;
// reconstruction never transfers a workload grant, cached lease or clock origin.
func centralNativeEventClient(t *testing.T, ctx context.Context, flow *identity.CentralFlow, cfg authconfig.CentralIdentityConfig, options provider.CentralEventBrokerOptions) centralNativeEventComposition {
	t.Helper()
	store, ok := flow.Store.(identity.CentralEventStore)
	require.True(t, ok, "the real session store must own the ordinary inbox")
	authority := &centralNativeEventAuthority{CentralEventStatusClient: provider.NewCentralEventStatusClient(provider.CentralAuthorityOptions{
		BaseURL: cfg.APIURL, TokenURL: cfg.IssuerURL + "/protocol/openid-connect/token",
		WorkloadClientID: cfg.WorkloadClientID, WorkloadClientSecret: cfg.WorkloadClientSecret,
	})}
	t.Cleanup(authority.CloseIdleConnections)
	consumer, err := identity.NewCentralEventConsumer(authority, store, flow.Options.Policy, time.Now)
	require.NoError(t, err)
	subscriber, err := provider.OpenCentralEventSubscriber(ctx, options, consumer)
	require.NoError(t, err)
	result := centralNativeEventComposition{subscriber: subscriber, authority: authority}
	t.Cleanup(func() { centralNativeCloseEvents(t, result) })
	return result
}

// centralNativeCloseEvents joins the production adapter before closing its HTTP pool.
// Cleanup has its own finite resource bound after the scenario context ends;
// repeated close calls cannot create another connection or another receipt.
func centralNativeCloseEvents(t *testing.T, composition centralNativeEventComposition) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, composition.subscriber.Close(ctx))
	composition.authority.CloseIdleConnections()
}

// centralNativeEventInspector uses separate TEST read-only broker credentials.
// It can inspect the exact stream and durable consumer but cannot publish,
// acknowledge, delete, create resources or select another product namespace.
func centralNativeEventInspector(t *testing.T, ctx context.Context, options provider.CentralEventBrokerOptions) (jetstream.Consumer, func()) {
	t.Helper()
	closed := make(chan struct{})
	connection, err := nats.Connect(options.ServerURL,
		nats.UserInfo(centralNativeRequired(t, "GETTOK_NATIVE_NATS_INSPECTOR_USER"), centralNativeRequired(t, "GETTOK_NATIVE_NATS_INSPECTOR_PASSWORD")),
		nats.CustomInboxPrefix("_INBOX.identity.inspect.gettok"), nats.NoReconnect(),
		nats.IgnoreDiscoveredServers(), nats.Timeout(3*time.Second),
		nats.ClosedHandler(func(*nats.Conn) { close(closed) }))
	require.NoError(t, err)
	closeInspector := func() {
		connection.Close()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("native broker inspector did not complete connection cleanup")
		}
	}
	t.Cleanup(closeInspector)
	broker, err := jetstream.New(connection)
	require.NoError(t, err)
	consumer, err := broker.Consumer(ctx, options.Stream, options.Durable)
	require.NoError(t, err)
	return consumer, closeInspector
}

// centralNativeReadEventReceipt reads one completed transition and its projection.
// It accepts no stale pending receipt or duplicate matching rows. The exact
// event body, timestamps and status JSON become the replay-stability oracle.
func centralNativeReadEventReceipt(ctx context.Context, db *sql.DB, account identity.CentralAccountReference, revision uint64) (centralNativeEventReceipt, error) {
	rows, err := db.QueryContext(ctx, `SELECT i.event_id::text,i.event_evidence::text,i.received_at,i.applied_at,
 b.status_evidence::text,b.updated_at FROM central_identity_lifecycle_inbox i
 JOIN central_identity_bindings b ON b.authority_incarnation=i.authority_incarnation AND b.account_id=i.account_id
 WHERE i.authority_incarnation=$1 AND i.account_id=$2 AND i.state='applied'
 AND (i.event_evidence->>'Revision')::bigint>$3`, account.AuthorityIncarnation, account.AccountID, int64(revision))
	if err != nil {
		return centralNativeEventReceipt{}, err
	}
	defer func() { _ = rows.Close() }()
	var result centralNativeEventReceipt
	if !rows.Next() {
		return result, errors.New("native lifecycle receipt is not applied")
	}
	if err := rows.Scan(&result.eventID, &result.evidence, &result.receivedAt, &result.appliedAt, &result.projection, &result.updatedAt); err != nil {
		return result, err
	}
	if rows.Next() || rows.Err() != nil {
		return result, errors.New("native lifecycle receipt is not an exact single transition")
	}
	var event identity.CentralAccountEvent
	var status identity.CentralStatusEvidence
	if json.Unmarshal([]byte(result.evidence), &event) != nil || json.Unmarshal([]byte(result.projection), &status) != nil ||
		event.Validate() != nil || event.EventID != result.eventID || event.Account != account || event.ConsumerID != "gettok" ||
		event.Kind != identity.CentralEventEligibility || status.Account != account || status.ConsumerID != event.ConsumerID ||
		status.Eligibility != identity.CentralEligibilitySuspended || status.Revision < event.Revision ||
		status.SecurityEpoch < event.SecurityEpoch || status.AttachmentGeneration < event.AttachmentGeneration ||
		result.receivedAt.IsZero() || result.appliedAt.Before(result.receivedAt) {
		return result, errors.New("native lifecycle receipt or projection does not match the committed suspension")
	}
	return result, nil
}

// centralNativePrepareLifecycle drains real prior messages before the existing
// suspension command, preserving the original live session. Its returned
// continuation owns the actual ACK-loss and reconstruction proof after that
// command; the source operation itself remains the producer-owned lifecycle CLI.
//
// The whole additional scenario has one thirty-second deadline inside the
// unchanged native test timeout. Every broker connection is joined on cleanup,
// and no test clock, evidence timestamp, SQL deadline or production policy is
// changed. The later HTTP rejection remains bounded by the original cookie's
// still-live proof and is distinct from the earlier native-provider logout case.
func centralNativePrepareLifecycle(t *testing.T, db *sql.DB, flow *identity.CentralFlow, cfg authconfig.CentralIdentityConfig, client *http.Client, origin *url.URL, session centralNativeSession, account identity.CentralAccountReference, revision uint64) (context.Context, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	options := provider.CentralEventBrokerOptions{
		ServerURL: cfg.LifecycleBrokerURL, User: cfg.LifecycleBrokerUser, Password: cfg.LifecycleBrokerPassword,
		Stream: cfg.LifecycleStream, Durable: cfg.LifecycleDurable, ConsumerID: cfg.ConsumerID,
		AuthorityIncarnation: cfg.AuthorityIncarnation, TestLoopback: cfg.TestLoopback,
	}
	require.NoError(t, options.Validate())
	var secret string
	for _, cookie := range client.Jar.Cookies(origin) {
		if cookie.Name == "gettok-central-test" {
			secret = cookie.Value
		}
	}
	require.Len(t, secret, 64)
	issued, err := flow.Store.ReadSession(ctx, identity.CentralSecretDigest(secret))
	require.NoError(t, err)
	require.Equal(t, account, issued.Account)
	require.Equal(t, session.User.ID, issued.LocalUserID)
	require.True(t, session.ExpiresAt.Equal(issued.ExpiresAt))
	require.Nil(t, issued.RevokedAt)
	var userCount int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&userCount))
	initial := centralNativeEventClient(t, ctx, flow, cfg, options)
	empty := false
	for range 32 {
		consumed, err := initial.subscriber.ConsumeNext(ctx)
		require.NoError(t, err)
		if !consumed {
			empty = true
			break
		}
	}
	require.True(t, empty, "the real bounded empty pull must succeed without a transport refusal")
	var afterCount int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&afterCount))
	require.Equal(t, userCount, afterCount, "events for unbound accounts cannot create local users")
	centralNativeCloseEvents(t, initial)
	inspector, closeInspector := centralNativeEventInspector(t, ctx, options)
	before, err := inspector.Info(ctx)
	require.NoError(t, err)
	require.Zero(t, before.NumAckPending)
	require.Zero(t, before.NumPending)
	relay, err := newCentralNativeAckRelay(ctx, options.ServerURL, options.Stream, options.Durable,
		func(readCtx context.Context) (centralNativeEventReceipt, error) {
			receipt, err := centralNativeReadEventReceipt(readCtx, db, account, revision)
			if err != nil {
				return receipt, err
			}
			retained, err := flow.Store.ReadSession(readCtx, issued.Digest)
			if err != nil || !reflect.DeepEqual(issued, retained) || !time.Now().Add(identity.CentralClockUncertainty).Before(issued.ExpiresAt) {
				return receipt, errors.New("native lifecycle delivery changed or exhausted original session proof")
			}
			return receipt, nil
		})
	require.NoError(t, err)
	t.Cleanup(func() {
		cancel()
		cleanup, release := context.WithTimeout(context.Background(), 5*time.Second)
		defer release()
		require.NoError(t, relay.Close(cleanup))
	})
	proxied := options
	proxied.ServerURL = relay.address()
	uncertain := centralNativeEventClient(t, ctx, flow, cfg, proxied)
	return ctx, func() {
		centralNativeFinishLifecycle(t, ctx, db, flow, cfg, options, issued, revision, uncertain, relay, inspector, before)
		closeInspector()
		cancel()
		t.Log(`{"nativeGetTokLifecycle":"passed","transport":"actual-nats-jetstream","ackLoss":"after-local-commit-before-broker-ack","replay":"applied-without-status","compositionRestart":"same-go-process"}`)
	}
}

// centralNativeFinishLifecycle requires real commit-before-loss and ACK-only replay.
// A live owner deadline, retained exact receipt and broker pending count rule out
// an empty pull, unrelated failure or timeout being relabeled as successful loss.
func centralNativeFinishLifecycle(t *testing.T, ctx context.Context, db *sql.DB, flow *identity.CentralFlow, cfg authconfig.CentralIdentityConfig, options provider.CentralEventBrokerOptions, issued identity.CentralSession, revision uint64, uncertain centralNativeEventComposition, relay *centralNativeAckRelay, inspector jetstream.Consumer, before *jetstream.ConsumerInfo) {
	t.Helper()
	var consumed bool
	var err error
	for range 8 {
		consumed, err = uncertain.subscriber.ConsumeNext(ctx)
		require.False(t, consumed, "no ACK may complete before the selected loss")
		if err != nil {
			break
		}
	}
	require.ErrorIs(t, err, identity.ErrCentralUnavailable)
	require.NoError(t, ctx.Err(), "actual transport loss must precede the scenario deadline")
	var committed centralNativeAckObservation
	select {
	case committed = <-relay.observed:
	case <-ctx.Done():
		t.Fatal("the relay did not observe the committed receipt before losing the ACK")
	}
	require.NoError(t, committed.err)
	require.Equal(t, int64(1), uncertain.authority.calls.Load(), "the failed ACK follows one actual status reconciliation")
	centralNativeCloseEvents(t, uncertain)
	cleanup, release := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	require.NoError(t, relay.Close(cleanup))
	release()
	pending, err := inspector.Info(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, pending.NumAckPending)
	require.Zero(t, pending.NumPending)
	require.Equal(t, before.AckFloor.Stream, pending.AckFloor.Stream)
	require.Greater(t, pending.Delivered.Stream, before.Delivered.Stream)
	restarted := centralNativeEventClient(t, ctx, flow, cfg, options)
	replayed := false
	for range 8 {
		consumed, err := restarted.subscriber.ConsumeNext(ctx)
		require.NoError(t, err)
		if consumed {
			replayed = true
			break
		}
	}
	require.True(t, replayed, "the same durable must redeliver after its real ACK wait")
	require.Zero(t, restarted.authority.calls.Load(), "an applied duplicate must not fetch a fresh status lease")
	after, err := inspector.Info(ctx)
	require.NoError(t, err)
	require.Zero(t, after.NumAckPending)
	require.Equal(t, pending.Delivered.Stream, after.Delivered.Stream)
	require.Equal(t, pending.Delivered.Stream, after.AckFloor.Stream)
	require.Greater(t, after.Delivered.Consumer, pending.Delivered.Consumer, "the original broker sequence was really redelivered")
	receipt, err := centralNativeReadEventReceipt(ctx, db, issued.Account, revision)
	require.NoError(t, err)
	require.Equal(t, committed.receipt, receipt, "replay preserves original inbox and status timestamps")
	retained, err := flow.Store.ReadSession(ctx, issued.Digest)
	require.NoError(t, err)
	require.Equal(t, issued, retained, "event status cannot rewrite human proof or issued counters")
	require.True(t, time.Now().Add(identity.CentralClockUncertainty).Before(issued.ExpiresAt))
	consumed, err = restarted.subscriber.ConsumeNext(ctx)
	require.NoError(t, err)
	require.False(t, consumed, "confirmed completion leaves a real empty pull")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	consumed, err = restarted.subscriber.ConsumeNext(cancelled)
	require.False(t, consumed)
	require.ErrorIs(t, err, identity.ErrCentralUnavailable, "caller cancellation is not an empty pull")
	centralNativeCloseEvents(t, restarted)
	consumed, err = restarted.subscriber.ConsumeNext(ctx)
	require.False(t, consumed)
	require.ErrorIs(t, err, identity.ErrCentralUnavailable, "a closed transport is not an empty pull")
}

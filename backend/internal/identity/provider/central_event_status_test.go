package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	identityv1 "github.com/agent-teams-ai/identity/packages/contracts/gen/go/identity/v1"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_event_status_test.go checks ordinary delivery's separately owned
// status transport through real local HTTP and generated Connect requests.
// These boundary tests observe the fixed workload scope, real timeout header
// and cancellation of the grant owner; they make no provider-E2E claim.

// TestCentralEventStatusRetainsFixedScopeAndWireDeadline verifies actual grant
// and generated RPC requests. The event client reuses only its own grant and
// caps a long delivery context at the unchanged authority request budget.
func TestCentralEventStatusRetainsFixedScopeAndWireDeadline(t *testing.T) {
	var grants, reads atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "event-status-client" || secret != "event-status-secret" || r.ParseForm() != nil ||
			r.Form.Get("scope") != "identity.status:read" || r.Form.Get("grant_type") != "client_credentials" {
			t.Error("ordinary event grant changed its configured purpose")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		grants.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"event-status-token","token_type":"Bearer","expires_in":300}`))
	})
	mux.Handle("/identity.v1.IdentityService/GetAccountStatus",
		connect.NewUnaryHandler("/identity.v1.IdentityService/GetAccountStatus",
			func(_ context.Context, request *connect.Request[identityv1.GetAccountStatusRequest]) (*connect.Response[identityv1.GetAccountStatusResponse], error) {
				reads.Add(1)
				if request.Header().Get("Authorization") != "Bearer event-status-token" {
					t.Error("ordinary event status lost its own credential")
				}
				timeout, err := strconv.ParseInt(request.Header().Get("Connect-Timeout-Ms"), 10, 64)
				if err != nil || timeout <= 0 || timeout > 5000 {
					t.Error("ordinary event status exceeded the authority wire timeout")
				}
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("private status refusal"))
			}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := NewCentralEventStatusClient(CentralAuthorityOptions{BaseURL: server.URL, TokenURL: server.URL + "/token", WorkloadClientID: "event-status-client", WorkloadClientSecret: "event-status-secret"})
	t.Cleanup(client.CloseIdleConnections)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for range 2 {
		_, err := client.GetAccountStatus(ctx, identity.CentralAccountReference{AccountID: "019acf27-a591-7000-8000-000000000001", AuthorityIncarnation: "authority-test"})
		require.ErrorIs(t, err, identity.ErrCentralUnavailable)
	}
	require.Equal(t, int32(1), grants.Load())
	require.Equal(t, int32(2), reads.Load())
}

// TestCentralEventStatusCancellationJoinsActualGrant cancels the real HTTP
// request while the provider endpoint is still serving it. Both client call
// and server handler must finish before their owning transports are closed.
func TestCentralEventStatusCancellationJoinsActualGrant(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	handlerDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		// net/http observes peer cancellation after the POST body is consumed.
		if err := r.ParseForm(); err != nil {
			t.Error("the real workload grant body could not be read")
			return
		}
		close(started)
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	defer server.Close()
	client := NewCentralEventStatusClient(CentralAuthorityOptions{BaseURL: server.URL, TokenURL: server.URL + "/token", WorkloadClientID: "event-status-client", WorkloadClientSecret: "event-status-secret"})
	defer client.CloseIdleConnections()
	request, stop := context.WithCancel(ctx)
	defer stop()
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := client.GetAccountStatus(request, identity.CentralAccountReference{AccountID: "019acf27-a591-7000-8000-000000000001", AuthorityIncarnation: "authority-test"})
		result <- err
	}()
	defer func() {
		stop()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the owned event grant call did not stop before transport cleanup")
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the real workload grant did not start")
	}
	stop()
	select {
	case err := <-result:
		require.ErrorIs(t, err, identity.ErrCentralUnavailable)
	case <-ctx.Done():
		t.Fatal("the delivery grant did not observe its owner cancellation")
	}
	select {
	case <-handlerDone:
	case <-ctx.Done():
		t.Fatal("the cancelled grant handler did not release its real request")
	}
	require.NoError(t, ctx.Err(), "cancellation must complete before the original test bound")
}

package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/agent-teams-ai/identity/packages/contracts/gen/go/identity/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_closure_test.go exercises terminal transport through actual Connect
// handlers and local HTTP requests. It checks the fixed credential purpose,
// lossless participant tuple, positive report acknowledgement and malformed
// page rejection independently of the core's durable-commit sequencing tests.
//
// Handler responses exercise the actual generated client, including protobuf
// defaults and typed protocol refusals. Tests reject private server diagnostics
// and count grants separately from reports, so token acquisition cannot replace
// an acknowledgement assertion. A cancelled real grant must finish through its
// caller-owned request before cleanup closes the server; no virtual clock or
// fake credential grant stands in for that transport cancellation boundary.
// Separate idle pools are checked through actual connection reuse, so cleanup
// of one terminal adapter cannot silently close another adapter's connections.

// centralClosureWireFixture returns one lossless terminal reference for protocol assertions.
func centralClosureWireFixture() *identityv1.ClosureParticipantReference {
	return &identityv1.ClosureParticipantReference{Account: &identityv1.AccountReference{AccountId: "00000000-0000-4000-8000-000000000001", AuthorityIncarnation: "authority-test"}, ClosureRevision: 9_007_199_254_740_995, ParticipantGeneration: 1, ManifestVersion: 1}
}

// TestCentralClosureIdleCleanupPreservesOtherClients warms two real connection
// pools and closes only one client's idle resources. The other client must
// reuse its own connection, while the closed client must acquire a new one.
func TestCentralClosureIdleCleanupPreservesOtherClients(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(server.Close)
	first := NewCentralClosureClient(CentralAuthorityOptions{BaseURL: server.URL})
	second := NewCentralClosureClient(CentralAuthorityOptions{BaseURL: server.URL})
	t.Cleanup(first.CloseIdleConnections)
	t.Cleanup(second.CloseIdleConnections)
	request := func(client *CentralClosureClient) bool {
		var reused atomic.Bool
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { reused.Store(info.Reused) }}
		outbound, err := http.NewRequestWithContext(httptrace.WithClientTrace(t.Context(), trace), http.MethodGet, server.URL, nil)
		require.NoError(t, err)
		response, err := client.workload.http.Do(outbound)
		require.NoError(t, err)
		require.Equal(t, http.StatusNoContent, response.StatusCode)
		require.NoError(t, response.Body.Close())
		return reused.Load()
	}
	request(first)
	request(second)
	first.CloseIdleConnections()
	require.True(t, request(second), "closing one terminal client must preserve another client's idle connection")
	require.False(t, request(first), "closed idle resources must not be reused by their owner")
}

// TestCentralClosureClientUsesTerminalPurposeAndExactRepair follows pending,
// report and repair inspection through real generated RPCs. The dedicated
// credential scope and complete immutable tuple must survive each boundary.
func TestCentralClosureClientUsesTerminalPurposeAndExactRepair(t *testing.T) {
	reference := centralClosureWireFixture()
	var grants, reports atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if r.ParseForm() != nil || !ok || id != "terminal-client" || secret != "terminal-secret" || r.Form.Get("scope") != "identity.closure:participate" || r.Form.Get("grant_type") != "client_credentials" {
			t.Error("terminal grant did not preserve its configured credential purpose")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		grants.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"terminal-token","token_type":"Bearer","expires_in":60}`))
	})
	const pending = "/identity.v1.IdentityClosureService/ListPendingClosures"
	mux.Handle(pending, connect.NewUnaryHandler(pending, func(_ context.Context, request *connect.Request[identityv1.ListPendingClosuresRequest]) (*connect.Response[identityv1.ListPendingClosuresResponse], error) {
		if request.Header().Get("Authorization") != "Bearer terminal-token" || request.Msg.Limit != identity.CentralClosurePageLimit || request.Msg.AfterAccountId != "" {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("unexpected terminal request"))
		}
		return connect.NewResponse(&identityv1.ListPendingClosuresResponse{Participants: []*identityv1.ClosureParticipantReference{reference}}), nil
	}))
	const report = "/identity.v1.IdentityClosureService/ReportClosure"
	mux.Handle(report, connect.NewUnaryHandler(report, func(_ context.Context, request *connect.Request[identityv1.ReportClosureRequest]) (*connect.Response[identityv1.ReportClosureResponse], error) {
		if request.Header().Get("Authorization") != "Bearer terminal-token" || !proto.Equal(reference, request.Msg.Participant) || request.Msg.Outcome != identityv1.ClosureReceiptOutcome_CLOSURE_RECEIPT_OUTCOME_REPAIR_REQUIRED {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("unexpected repair assertion"))
		}
		reports.Add(1)
		return connect.NewResponse(&identityv1.ReportClosureResponse{Accepted: true}), nil
	}))
	const repair = "/identity.v1.IdentityClosureService/ListRepairRequiredClosures"
	mux.Handle(repair, connect.NewUnaryHandler(repair, func(_ context.Context, request *connect.Request[identityv1.ListRepairRequiredClosuresRequest]) (*connect.Response[identityv1.ListRepairRequiredClosuresResponse], error) {
		if request.Header().Get("Authorization") != "Bearer terminal-token" || request.Msg.Limit != identity.CentralClosurePageLimit || request.Msg.AfterAccountId != "" {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("unexpected repair inspection"))
		}
		return connect.NewResponse(&identityv1.ListRepairRequiredClosuresResponse{Participants: []*identityv1.ClosureParticipantReference{reference}}), nil
	}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := NewCentralClosureClient(CentralAuthorityOptions{BaseURL: server.URL, TokenURL: server.URL + "/token", WorkloadClientID: "terminal-client", WorkloadClientSecret: "terminal-secret"})
	t.Cleanup(client.CloseIdleConnections)
	page, err := client.ListPendingClosures(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, page.Participants, 1)
	require.Equal(t, reference.ClosureRevision, page.Participants[0].ClosureRevision)
	require.NoError(t, client.ReportRepairRequired(t.Context(), page.Participants[0]))
	repaired, err := client.ListRepairRequiredClosures(t.Context(), "")
	require.NoError(t, err)
	require.Equal(t, page, repaired)
	require.EqualValues(t, 1, grants.Load())
	require.EqualValues(t, 1, reports.Load())
}

// TestCentralClosureClientRejectsMalformedPages sends invalid references through
// the generated wire transport. No default version, overflow, duplicate account
// or contradictory cursor may become a participant at the product boundary.
func TestCentralClosureClientRejectsMalformedPages(t *testing.T) {
	for _, row := range []struct {
		name   string                                        // rejected protocol shape
		change func(*identityv1.ListPendingClosuresResponse) // malformed bounded page mutation
	}{
		{"missing account", func(p *identityv1.ListPendingClosuresResponse) { p.Participants[0].Account = nil }},
		{"missing version", func(p *identityv1.ListPendingClosuresResponse) { p.Participants[0].ManifestVersion = 0 }},
		{"unknown version", func(p *identityv1.ListPendingClosuresResponse) { p.Participants[0].ManifestVersion = 2 }},
		{"counter overflow", func(p *identityv1.ListPendingClosuresResponse) { p.Participants[0].ClosureRevision = 1 << 63 }},
		{"absent generation", func(p *identityv1.ListPendingClosuresResponse) { p.Participants[0].ParticipantGeneration = 0 }},
		{"noncanonical account", func(p *identityv1.ListPendingClosuresResponse) {
			p.Participants[0].Account.AccountId = "urn:uuid:" + p.Participants[0].Account.AccountId
		}},
		{"duplicate participant", func(p *identityv1.ListPendingClosuresResponse) {
			p.Participants = append(p.Participants, centralClosureWireFixture())
		}},
		{"invented cursor", func(p *identityv1.ListPendingClosuresResponse) {
			p.NextAfterAccountId = p.Participants[0].Account.AccountId
		}},
		{"oversized page", func(p *identityv1.ListPendingClosuresResponse) {
			for range identity.CentralClosurePageLimit {
				p.Participants = append(p.Participants, centralClosureWireFixture())
			}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			page := &identityv1.ListPendingClosuresResponse{Participants: []*identityv1.ClosureParticipantReference{centralClosureWireFixture()}}
			row.change(page)
			mux := http.NewServeMux()
			mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"terminal-token","token_type":"Bearer","expires_in":60}`))
			})
			const procedure = "/identity.v1.IdentityClosureService/ListPendingClosures"
			mux.Handle(procedure, connect.NewUnaryHandler(procedure, func(context.Context, *connect.Request[identityv1.ListPendingClosuresRequest]) (*connect.Response[identityv1.ListPendingClosuresResponse], error) {
				return connect.NewResponse(page), nil
			}))
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			client := NewCentralClosureClient(CentralAuthorityOptions{BaseURL: server.URL, TokenURL: server.URL + "/token"})
			t.Cleanup(client.CloseIdleConnections)
			got, err := client.ListPendingClosures(t.Context(), "")
			require.ErrorIs(t, err, identity.ErrCentralEvidenceInvalid)
			require.Empty(t, got.Participants)
		})
	}
}

// TestCentralClosureClientRequiresPositiveAcknowledgement distinguishes a true
// accepted report from default response and actual remote refusal. Only bare
// credential rejection retries, and no private remote diagnostic escapes locally.
func TestCentralClosureClientRequiresPositiveAcknowledgement(t *testing.T) {
	for _, row := range []struct {
		name  string       // acknowledgement failure variant
		code  connect.Code // optional explicit protocol refusal
		calls int32        // maximum actual report attempts
		want  error        // stable local rejection category
	}{
		{"default false", 0, 1, identity.ErrCentralEvidenceInvalid},
		{"permission denied", connect.CodePermissionDenied, 1, identity.ErrCentralEvidenceInvalid},
		{"credential refused twice", connect.CodeUnauthenticated, 2, identity.ErrCentralUnavailable},
		{"authority unavailable", connect.CodeUnavailable, 1, identity.ErrCentralUnavailable},
	} {
		t.Run(row.name, func(t *testing.T) {
			var grants, calls atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
				grants.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"terminal-token","token_type":"Bearer","expires_in":60}`))
			})
			const procedure = "/identity.v1.IdentityClosureService/ReportClosure"
			mux.Handle(procedure, connect.NewUnaryHandler(procedure, func(context.Context, *connect.Request[identityv1.ReportClosureRequest]) (*connect.Response[identityv1.ReportClosureResponse], error) {
				calls.Add(1)
				if row.code != 0 {
					return nil, connect.NewError(row.code, errors.New("private-terminal-diagnostic"))
				}
				return connect.NewResponse(&identityv1.ReportClosureResponse{}), nil
			}))
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			client := NewCentralClosureClient(CentralAuthorityOptions{BaseURL: server.URL, TokenURL: server.URL + "/token"})
			t.Cleanup(client.CloseIdleConnections)
			wire := centralClosureWireFixture()
			err := client.ReportRepairRequired(t.Context(), identity.CentralClosureReference{Account: identity.CentralAccountReference{AccountID: wire.Account.AccountId, AuthorityIncarnation: wire.Account.AuthorityIncarnation}, ClosureRevision: wire.ClosureRevision, ParticipantGeneration: wire.ParticipantGeneration, ManifestVersion: wire.ManifestVersion})
			require.ErrorIs(t, err, row.want)
			require.NotContains(t, err.Error(), "private-terminal-diagnostic")
			require.Equal(t, row.calls, calls.Load())
			require.Equal(t, row.calls, grants.Load())
		})
	}
}

// TestCentralClosureCredentialCancellationOwnsItsRequest holds the real token
// request until caller cancellation. Terminal shutdown must wait for that same
// request path, with no cached grant or detached shared refresh left behind.
func TestCentralClosureCredentialCancellationOwnsItsRequest(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			t.Error("cancelled terminal grant unexpectedly reached an RPC")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.ParseForm() != nil || r.Form.Get("scope") != "identity.closure:participate" {
			t.Error("terminal scope was lost before cancellation")
		}
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	client := NewCentralClosureClient(CentralAuthorityOptions{BaseURL: server.URL, TokenURL: server.URL + "/token"})
	t.Cleanup(client.CloseIdleConnections)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := client.ListPendingClosures(ctx, ""); result <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("terminal grant did not reach the actual HTTP request")
	}
	cancel()
	require.ErrorIs(t, <-result, identity.ErrCentralUnavailable)
	require.Empty(t, client.workload.cachedWorkloadCredential())
	_, err := client.ListPendingClosures(t.Context(), strings.Repeat("x", 1025))
	require.ErrorIs(t, err, identity.ErrCentralEvidenceInvalid)
}

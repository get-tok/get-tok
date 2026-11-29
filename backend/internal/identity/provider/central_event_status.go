package provider

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/agent-teams-ai/identity/packages/contracts/gen/go/identity/v1/identityv1connect"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_event_status.go supplies current account observations to the ordinary
// event recipient without taking ownership of browser authentication. It uses
// the same configured read-only workload client and fixed status scope, but owns
// a separate cache and HTTP transport. A delivered event cannot choose another
// consumer, request terminal authority, or acquire fresh human authentication.
//
// Credential acquisition runs synchronously under the delivery context. The
// lifecycle owner can therefore cancel and join the event worker before closing
// its connections, without leaving a browser-style shared refresh behind. The
// existing generated RPC decoder and five-second per-call deadline remain the
// common status boundary; a new observation never rewrites issued session proof.

// CentralEventStatusClient exposes only existing recipient-scoped account observations to delivery.
type CentralEventStatusClient struct {
	workload *centralWorkload                        // dedicated read-only credential cache
	client   identityv1connect.IdentityServiceClient // shared immutable status wire contract
}

// NewCentralEventStatusClient creates an owned read-only status transport after
// deployment validation. It performs no I/O and exposes no ResolveSelf method;
// callers close idle connections only after their delivery operations finish.
func NewCentralEventStatusClient(options CentralAuthorityOptions) *CentralEventStatusClient {
	workload := newCentralWorkload(options, "identity.status:read")
	workload.http.Transport = &http.Transport{
		Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true,
		MaxIdleConns: 16, IdleConnTimeout: 90 * time.Second,
	}
	return &CentralEventStatusClient{workload: workload, client: identityv1connect.NewIdentityServiceClient(workload.http, options.BaseURL, connect.WithReadMaxBytes(65536), connect.WithInterceptors(connect.UnaryInterceptorFunc(centralRPCDeadline)))}
}

// GetAccountStatus reads current attached account facts under the caller's
// delivery context. Workload renewal cannot outlive that call or substitute
// authentication evidence; the shared decoder retains every existing refusal.
func (c *CentralEventStatusClient) GetAccountStatus(ctx context.Context, account identity.CentralAccountReference) (identity.CentralStatusEvidence, error) {
	return c.workload.readAccountStatus(ctx, account, c.client, c.credential)
}

// CloseIdleConnections releases only this adapter's pool after its owner joins delivery.
func (c *CentralEventStatusClient) CloseIdleConnections() { c.workload.http.CloseIdleConnections() }

// credential refreshes the fixed status grant synchronously under its delivery
// owner. Missing, cancelled or expired results refuse the read instead of
// launching detached work or sharing a browser request's credential lifetime.
func (c *CentralEventStatusClient) credential(ctx context.Context) (string, error) {
	if err := c.workload.fetchWorkloadCredential(ctx); err != nil {
		return "", err
	}
	if token := c.workload.cachedWorkloadCredential(); ctx.Err() == nil && token != "" {
		return token, nil
	}
	return "", identity.ErrCentralUnavailable
}

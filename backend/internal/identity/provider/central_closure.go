package provider

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/agent-teams-ai/identity/packages/contracts/gen/go/identity/v1"
	"github.com/agent-teams-ai/identity/packages/contracts/gen/go/identity/v1/identityv1connect"
	"github.com/google/uuid"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_closure.go adapts the terminal-purpose Identity service without
// exposing ordinary status or human authentication operations. Its dedicated
// client credential requests only closure participation, and requests never
// carry a consumer selector. The local core owns durable fencing before reports.
//
// Every read is bounded to sixteen exact participant references. Conversion
// rejects missing references, unsupported versions, invalid counters and cursor
// contradictions before returning any participant to the core. This adapter
// can report only repair-required, because local funds and outstanding product
// effects have not been qualified for erasure or historical absence. Token
// refresh is synchronous with the caller's context so stopping the poller also
// waits for its credential work instead of leaving a detached refresh behind.

// CentralClosureClient owns generated terminal transport and a distinct purpose-specific cache.
type CentralClosureClient struct {
	workload *centralWorkload                               // dedicated terminal credential owner
	client   identityv1connect.IdentityClosureServiceClient // immutable generated terminal protocol
}

// NewCentralClosureClient constructs terminal transport from separately
// validated deployment credentials. Its scope is fixed here, independent of
// request data, and its credential cache is never shared with ordinary status.
// Its own standard transport keeps idle cleanup local; the existing five-second
// client deadline and system certificate verification govern every request.
func NewCentralClosureClient(options CentralAuthorityOptions) *CentralClosureClient {
	workload := newCentralWorkload(options, "identity.closure:participate")
	workload.http.Transport = &http.Transport{
		Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true,
		MaxIdleConns: 100, IdleConnTimeout: 90 * time.Second,
	}
	return &CentralClosureClient{workload: workload, client: identityv1connect.NewIdentityClosureServiceClient(workload.http, options.BaseURL, connect.WithReadMaxBytes(65536), connect.WithInterceptors(connect.UnaryInterceptorFunc(centralRPCDeadline)))}
}

// ListPendingClosures reads one bounded recipient-scoped page without claiming
// a lease or settling any participant. Bare credential rejection permits one
// refresh; account, tuple and policy refusals never acquire broader authority.
func (c *CentralClosureClient) ListPendingClosures(ctx context.Context, afterAccountID string) (identity.CentralClosurePage, error) {
	if afterAccountID != "" && !centralClosureAccountID(afterAccountID) {
		return identity.CentralClosurePage{}, identity.ErrCentralEvidenceInvalid
	}
	for range 2 {
		credential, err := c.terminalCredential(ctx)
		if err != nil {
			return identity.CentralClosurePage{}, err
		}
		request := connect.NewRequest(&identityv1.ListPendingClosuresRequest{Limit: identity.CentralClosurePageLimit, AfterAccountId: afterAccountID})
		request.Header().Set("Authorization", "Bearer "+credential)
		response, err := c.client.ListPendingClosures(ctx, request)
		if err != nil {
			if rejectedWorkloadCredential(err) {
				c.workload.discardWorkloadCredential(credential)
				continue
			}
			return identity.CentralClosurePage{}, centralRPCError(err)
		}
		return centralClosurePage(response.Msg.GetParticipants(), response.Msg.GetNextAfterAccountId(), afterAccountID)
	}
	return identity.CentralClosurePage{}, identity.ErrCentralUnavailable
}

// ListRepairRequiredClosures inspects already reported unresolved obligations
// through the same narrow terminal authority. Reading this page cannot reopen
// work, change the captured reference or claim that product cleanup finished.
func (c *CentralClosureClient) ListRepairRequiredClosures(ctx context.Context, afterAccountID string) (identity.CentralClosurePage, error) {
	if afterAccountID != "" && !centralClosureAccountID(afterAccountID) {
		return identity.CentralClosurePage{}, identity.ErrCentralEvidenceInvalid
	}
	for range 2 {
		credential, err := c.terminalCredential(ctx)
		if err != nil {
			return identity.CentralClosurePage{}, err
		}
		request := connect.NewRequest(&identityv1.ListRepairRequiredClosuresRequest{Limit: identity.CentralClosurePageLimit, AfterAccountId: afterAccountID})
		request.Header().Set("Authorization", "Bearer "+credential)
		response, err := c.client.ListRepairRequiredClosures(ctx, request)
		if err != nil {
			if rejectedWorkloadCredential(err) {
				c.workload.discardWorkloadCredential(credential)
				continue
			}
			return identity.CentralClosurePage{}, centralRPCError(err)
		}
		return centralClosurePage(response.Msg.GetParticipants(), response.Msg.GetNextAfterAccountId(), afterAccountID)
	}
	return identity.CentralClosurePage{}, identity.ErrCentralUnavailable
}

// ReportRepairRequired submits only the supplied immutable participant tuple
// and the unresolved cleanup outcome. The caller commits its local fence first;
// a lost response can retry exactly, while a default or false acknowledgement
// remains invalid evidence and cannot be counted as a settled report.
func (c *CentralClosureClient) ReportRepairRequired(ctx context.Context, reference identity.CentralClosureReference) error {
	if identity.ValidateCentralClosure(reference) != nil || !centralClosureAccountID(reference.Account.AccountID) {
		return identity.ErrCentralEvidenceInvalid
	}
	for range 2 {
		credential, err := c.terminalCredential(ctx)
		if err != nil {
			return err
		}
		request := connect.NewRequest(&identityv1.ReportClosureRequest{
			Participant: &identityv1.ClosureParticipantReference{Account: &identityv1.AccountReference{AccountId: reference.Account.AccountID, AuthorityIncarnation: reference.Account.AuthorityIncarnation}, ClosureRevision: reference.ClosureRevision, ParticipantGeneration: reference.ParticipantGeneration, ManifestVersion: reference.ManifestVersion},
			Outcome:     identityv1.ClosureReceiptOutcome_CLOSURE_RECEIPT_OUTCOME_REPAIR_REQUIRED,
		})
		request.Header().Set("Authorization", "Bearer "+credential)
		response, err := c.client.ReportClosure(ctx, request)
		if err != nil {
			if rejectedWorkloadCredential(err) {
				c.workload.discardWorkloadCredential(credential)
				continue
			}
			return centralRPCError(err)
		}
		if !response.Msg.GetAccepted() {
			return identity.ErrCentralEvidenceInvalid
		}
		return nil
	}
	return identity.ErrCentralUnavailable
}

// CloseIdleConnections releases terminal transport connections after its
// caller has stopped and awaited polling. It performs no report, retry or
// remote state transition, and active calls retain their own cancellation.
func (c *CentralClosureClient) CloseIdleConnections() { c.workload.http.CloseIdleConnections() }

// terminalCredential obtains a bounded grant synchronously with the terminal
// caller. Concurrent cache misses may make separate grants, but cancellation
// leaves no detached network task and never extends a human admission deadline.
func (c *CentralClosureClient) terminalCredential(ctx context.Context) (string, error) {
	if err := c.workload.fetchWorkloadCredential(ctx); err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", identity.ErrCentralUnavailable
	}
	if token := c.workload.cachedWorkloadCredential(); token != "" {
		return token, nil
	}
	return "", identity.ErrCentralUnavailable
}

// centralClosurePage decodes exact protocol references before returning a page.
// Canonical account ordering and the complete cursor relationship are checked
// here; the core additionally binds every reference to configured authority continuity.
func centralClosurePage(values []*identityv1.ClosureParticipantReference, next, after string) (identity.CentralClosurePage, error) {
	page := identity.CentralClosurePage{}
	if len(values) > identity.CentralClosurePageLimit {
		return page, identity.ErrCentralEvidenceInvalid
	}
	previous := after
	for _, value := range values {
		if value == nil || value.GetAccount() == nil {
			return identity.CentralClosurePage{}, identity.ErrCentralEvidenceInvalid
		}
		account := value.GetAccount()
		reference := identity.CentralClosureReference{Account: identity.CentralAccountReference{AccountID: account.AccountId, AuthorityIncarnation: account.AuthorityIncarnation}, ClosureRevision: value.ClosureRevision, ParticipantGeneration: value.ParticipantGeneration, ManifestVersion: value.ManifestVersion}
		if identity.ValidateCentralClosure(reference) != nil || !centralClosureAccountID(account.AccountId) || account.AccountId <= previous {
			return identity.CentralClosurePage{}, identity.ErrCentralEvidenceInvalid
		}
		page.Participants = append(page.Participants, reference)
		previous = account.AccountId
	}
	wantNext := ""
	if len(values) == identity.CentralClosurePageLimit {
		wantNext = previous
	}
	if next != wantNext {
		return identity.CentralClosurePage{}, identity.ErrCentralEvidenceInvalid
	}
	page.NextAfterAccountID = next
	return page, nil
}

// centralClosureAccountID accepts only the producer's canonical lowercase UUID spelling.
func centralClosureAccountID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.String() == value
}

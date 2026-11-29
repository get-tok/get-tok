package identity

import (
	"context"
	"time"
)

// central_closure_consumer.go handles recipient-scoped terminal obligations
// through product-owned persistence and authority ports. Each accepted item
// first commits the durable local authentication fence, then reports that
// product cleanup still needs repair. No outcome claims erasure or absence.
//
// Authority and database transactions cannot share an atomic commit. A lost
// report leaves the obligation pending upstream and the local fence intact;
// replay submits the same immutable tuple after idempotent local persistence.
// The complete bounded page is validated before any write, so malformed or
// foreign authority evidence cannot partially establish local account fences.
// Cursor advancement requires every report to succeed, and a later sweep must
// start again because paging is not a durable acknowledgement or work lease.

const (
	// CentralClosurePageLimit bounds each terminal read and its local work batch
	// to the sixteen participants accepted by the qualified producer contract.
	CentralClosurePageLimit = 16
	// Polling waits thirty seconds between bounded pages; the twenty-second work
	// budget cancels stalled storage or transport before the next attempt begins.
	centralClosurePollInterval = 30 * time.Second
	centralClosurePageBudget   = 20 * time.Second
)

// CentralClosurePage carries one bounded, ordered set of authenticated participant references.
type CentralClosurePage struct {
	Participants       []CentralClosureReference // exact recipient-scoped immutable references
	NextAfterAccountID string                    // last account only for a full page
}

// CentralClosureBatch describes completed repair reports without claiming product cleanup completion.
type CentralClosureBatch struct {
	Processed          int    // reports accepted after durable local fences
	NextAfterAccountID string // next cursor only after complete page success
}

// CentralClosureAuthority reads obligations and records only the product's unresolved cleanup outcome.
type CentralClosureAuthority interface {
	// ListPendingClosures reads one fixed bounded page for the configured
	// terminal workload recipient. The caller cannot select another consumer,
	// and reading never settles a participant or changes its captured reference.
	ListPendingClosures(context.Context, string) (CentralClosurePage, error)
	// ReportRepairRequired records only the exact participant's unresolved
	// product cleanup state. Success requires a positive accepted response;
	// unknown, foreign and conflicting reports must remain refused.
	ReportRepairRequired(context.Context, CentralClosureReference) error
}

// CentralClosureConsumer commits local fences before acknowledging unresolved product cleanup obligations.
type CentralClosureConsumer struct {
	authority   CentralClosureAuthority // separately authenticated terminal authority
	store       CentralClosureStore     // existing transactional identity persistence owner
	incarnation string                  // configured authority continuity identifier
}

// NewCentralClosureConsumer binds the existing local owner and a separately
// authenticated terminal adapter. The configured authority incarnation is
// required before any remote participant can create a durable local fence.
func NewCentralClosureConsumer(authority CentralClosureAuthority, store CentralClosureStore, incarnation string) (*CentralClosureConsumer, error) {
	if authority == nil || store == nil || !centralIdentifier(incarnation) {
		return nil, ErrCentralEvidenceInvalid
	}
	return &CentralClosureConsumer{authority: authority, store: store, incarnation: incarnation}, nil
}

// ConsumePending processes one bounded page after validating every participant
// and the complete cursor relationship. Each report follows the corresponding
// committed fence; neither a failed store nor a cancelled call can acknowledge
// cleanup. Reporting failure preserves already committed fences and returns no
// advanced cursor, allowing the next attempt to reread pending obligations.
//
// Success means only that repair-required was accepted for each participant.
// Funds, ownership, outstanding registration effects and physical deletion
// remain with their existing product owners and must not be inferred from this
// result. The caller owns polling, deadlines and shutdown waiting.
func (c *CentralClosureConsumer) ConsumePending(ctx context.Context, afterAccountID string) (CentralClosureBatch, error) {
	result := CentralClosureBatch{}
	if ctx.Err() != nil {
		return result, ErrCentralUnavailable
	}
	if afterAccountID != "" && !centralIdentifier(afterAccountID) {
		return result, ErrCentralEvidenceInvalid
	}
	page, err := c.authority.ListPendingClosures(ctx, afterAccountID)
	if err != nil {
		return result, err
	}
	if err := validateCentralClosurePage(page, afterAccountID, c.incarnation); err != nil {
		return result, err
	}
	for _, reference := range page.Participants {
		if ctx.Err() != nil {
			return result, ErrCentralUnavailable
		}
		if err := c.store.RecordClosure(ctx, reference); err != nil {
			return result, err
		}
		if ctx.Err() != nil {
			return result, ErrCentralUnavailable
		}
		// The database commit is the acknowledgement boundary. A failed report
		// leaves the same fence available for replay without releasing local access.
		if err := c.authority.ReportRepairRequired(ctx, reference); err != nil {
			return result, err
		}
		result.Processed++
	}
	result.NextAfterAccountID = page.NextAfterAccountID
	return result, nil
}

// Run polls serial bounded pages until its owner cancels the supplied context.
// The first page starts immediately; every later attempt waits thirty seconds,
// including after failures, and each page has its own twenty-second budget.
// Failed work restarts the next sweep without an advanced cursor. Completed
// pages retain only an in-memory cursor, so restart rereads pending authority
// state instead of losing obligations behind a persisted high-water mark.
//
// Run creates no goroutine and closes its timer before returning. The owner must
// await that return before releasing storage or transport resources; observers
// run synchronously and must neither block nor include credentials in diagnostics.
func (c *CentralClosureConsumer) Run(ctx context.Context, onFailure func(error)) {
	cursor := ""
	for ctx.Err() == nil {
		pageCtx, cancel := context.WithTimeout(ctx, centralClosurePageBudget)
		batch, err := c.ConsumePending(pageCtx, cursor)
		cancel()
		if err != nil {
			cursor = ""
			if ctx.Err() == nil && onFailure != nil {
				onFailure(err)
			}
		} else {
			cursor = batch.NextAfterAccountID
		}
		// Waiting follows completed work, so slow pages cannot overlap another
		// iteration. Cancellation interrupts this wait and leaves pending work durable.
		timer := time.NewTimer(centralClosurePollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// validateCentralClosurePage rejects foreign, malformed or reordered pages
// before persistence. A full page carries its final account as the cursor;
// every shorter page must end the sweep without manufacturing additional work.
func validateCentralClosurePage(page CentralClosurePage, afterAccountID, incarnation string) error {
	if len(page.Participants) > CentralClosurePageLimit {
		return ErrCentralEvidenceInvalid
	}
	previous := afterAccountID
	for _, reference := range page.Participants {
		if ValidateCentralClosure(reference) != nil || reference.Account.AuthorityIncarnation != incarnation || reference.Account.AccountID <= previous {
			return ErrCentralEvidenceInvalid
		}
		previous = reference.Account.AccountID
	}
	wantNext := ""
	if len(page.Participants) == CentralClosurePageLimit {
		wantNext = previous
	}
	if page.NextAfterAccountID != wantNext {
		return ErrCentralEvidenceInvalid
	}
	return nil
}

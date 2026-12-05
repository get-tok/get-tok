package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/billing"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
	sharedpostgres "github.com/get-tok/get-tok/backend/shared-billing/postgres"
)

// shared_usage.go retains enrolled native completion commands and publishes
// their legacy settlement observations on the financial transaction. A binding
// explicitly identifies the captured payer and provider projection. Accepted
// commands keep that mapping even when enrollment changes before recovery.
// Native financial deduplication remains the authority for whether funds moved.
//
// Staging commits before funding, allowing a later worker to retry a failed
// transaction without repeating upstream execution. Funding, provider outbox,
// and a settlement receipt commit together. Recovery then invalidates caches
// and repairs analysis through an idempotent host callback; retained receipts
// distinguish that work from another financial attempt after a process crash.

const (
	sharedUsageSchemaVersion = 1                        // accepted command envelope version
	sharedUsageBatchLimit    = 50                       // maximum claims or exhausted classifications per pass
	sharedUsageAttemptLimit  = 10                       // bounded attempts within each financial or receipt phase
	sharedUsagePayloadLimit  = 1 << 20                  // maximum serialized accepted command bytes
	sharedUsageEventName     = "gettok_legacy_usage_v1" // non-billable legacy observation contract
)

var (
	// ErrSharedUsageBinding reports an enrolled key whose captured payer differs
	// from the explicit projection mapping; no alternate payer is chosen.
	ErrSharedUsageBinding = errors.New("shared billing shadow payer binding mismatch")
	// ErrSharedUsageHeld retains exhausted accepted evidence for reconciliation
	// without repeatedly attempting the same financial command automatically.
	ErrSharedUsageHeld = errors.New("shared billing completion is held for reconciliation")
	// ErrSharedUsageLeaseLost prevents a stale reconciliation worker from
	// reporting acknowledgement after a newer recovery attempt owns the receipt.
	ErrSharedUsageLeaseLost = errors.New("shared billing completion lease was lost")
)

// sharedUsageJournal binds the native queue and provider outbox to the same
// caller-owned database; it never acquires credentials or opens a network sink.
type sharedUsageJournal struct {
	db     *sql.DB               // native database pool
	outbox *sharedpostgres.Store // transactional provider usage participant
}

// sharedUsageBinding freezes explicit operator-provisioned provider references.
// Its payer must match authenticated native settlement; the remaining references
// identify the authorized Commerce and provider records for this enrollment.
type sharedUsageBinding struct {
	PayerUserID        int64  `json:"payer_user_id"`        // captured financial payer
	MerchantRef        string `json:"merchant_ref"`         // authorized Merchant reference
	ApplicationRef     string `json:"application_ref"`      // authorized Application reference
	BillingAccountRef  string `json:"billing_account_ref"`  // authorized commercial payer
	ExternalCustomerID string `json:"external_customer_id"` // provider projection identity
	ConnectionRef      string `json:"connection_ref"`       // configured provider connection
	TenantRef          string `json:"tenant_ref"`           // provider tenant routing scope
	EnvironmentID      string `json:"environment_id"`       // provider observation environment
	Version            int64  `json:"version"`              // mapping revision number
}

// sharedUsageCompletion retains a normalized command and its resolved mapping.
// RecordedAt is database acceptance time, not the model execution start time.
type sharedUsageCompletion struct {
	Version    int                         `json:"version"`     // durable envelope schema
	Command    billing.UsageBillingCommand `json:"command"`     // immutable native settlement input
	Binding    sharedUsageBinding          `json:"binding"`     // accepted projection mapping
	RecordedAt time.Time                   `json:"recorded_at"` // database completion recording time
}

// sharedUsageClaim identifies the exact recovery attempt owning one queued row.
// Receipt is present only after financial commit, so post-commit recovery never
// repeats a charge or decrements a cached amount.
type sharedUsageClaim struct {
	RequestID string // native financial operation key
	APIKeyID  int64  // captured credential accounting identity
	Attempts  int    // current recovery attempt fence
	Payload   []byte // immutable accepted command envelope
	Receipt   []byte // committed settlement result encoding
}

// SharedUsageReconcile repairs host projections from committed evidence. Return
// false when an asynchronous analysis row has not arrived; false and errors
// retain the receipt for bounded retry. Implementations must be idempotent.
type SharedUsageReconcile func(context.Context, billing.UsageBillingCommand, *billing.UsageBillingApplyResult) (bool, error)

// WithSharedUsageShadow returns a copy configured for explicit shadow enrollment.
// Call during application assembly before publishing the store. The original
// retains native behavior, and both copies retain the caller-owned database pool.
func (r *SettlementStore) WithSharedUsageShadow() (*SettlementStore, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("shared billing shadow requires a database")
	}
	outbox, err := sharedpostgres.NewStore(r.db)
	if err != nil {
		return nil, err
	}
	copy := *r
	copy.sharedUsage = &sharedUsageJournal{db: r.db, outbox: outbox}
	return &copy, nil
}

// prepare durably accepts an enrolled command before funding starts. A queued
// snapshot takes precedence over current enrollment; an absent or disabled
// binding leaves native settlement unchanged. Competing callers retain the
// first committed envelope and compare its fingerprint and captured payer.
//
// The staging transaction owns no financial effects. Failure of the first
// durable write returns to native completion; accepted rows survive later
// funding failure and recover independently of the in-memory worker.
func (j *sharedUsageJournal) prepare(ctx context.Context, cmd *billing.UsageBillingCommand) (*billing.UsageBillingCommand, error) {
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Staging failure releases its locks without discarding earlier accepted work.
	// Rollback after successful commit is harmless and has no financial effect.
	defer func() { _ = tx.Rollback() }()
	var payload []byte
	var state string
	var hasReceipt bool
	err = tx.QueryRowContext(ctx, `SELECT payload,status,result IS NOT NULL FROM gettok_shared_billing_completions
		WHERE request_id=$1 AND api_key_id=$2 FOR UPDATE`, cmd.RequestID, cmd.APIKeyID).Scan(&payload, &state, &hasReceipt)
	if errors.Is(err, sql.ErrNoRows) {
		entry := sharedUsageCompletion{Version: sharedUsageSchemaVersion, Command: *cmd}
		err = tx.QueryRowContext(ctx, `SELECT payer_user_id,merchant_ref,application_ref,
			billing_account_ref,external_customer_id,connection_ref,tenant_ref,environment_id,mapping_version,NOW()
			FROM gettok_shared_billing_bindings WHERE api_key_id=$1 AND enabled FOR SHARE`, cmd.APIKeyID).
			Scan(&entry.Binding.PayerUserID, &entry.Binding.MerchantRef, &entry.Binding.ApplicationRef,
				&entry.Binding.BillingAccountRef, &entry.Binding.ExternalCustomerID, &entry.Binding.ConnectionRef,
				&entry.Binding.TenantRef, &entry.Binding.EnvironmentID,
				&entry.Binding.Version, &entry.RecordedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return cmd, nil
		}
		if err != nil {
			return nil, err
		}
		if entry.Binding.PayerUserID != cmd.UserID {
			return nil, ErrSharedUsageBinding
		}
		payload, err = json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		if len(payload) > sharedUsagePayloadLimit {
			return nil, errors.New("shared billing completion exceeds size limit")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO gettok_shared_billing_completions
			(request_id,api_key_id,request_fingerprint,payload) VALUES($1,$2,$3,$4::jsonb)
			ON CONFLICT(request_id,api_key_id) DO NOTHING`, cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint, string(payload))
		if err != nil {
			return nil, err
		}
		// A concurrent writer may have won. Load its frozen mapping and command
		// instead of substituting the current attempt's newer enrollment observation.
		err = tx.QueryRowContext(ctx, `SELECT payload,status,result IS NOT NULL FROM gettok_shared_billing_completions
			WHERE request_id=$1 AND api_key_id=$2`, cmd.RequestID, cmd.APIKeyID).Scan(&payload, &state, &hasReceipt)
	}
	if err != nil {
		return nil, err
	}
	entry, err := decodeSharedCompletion(payload, cmd.RequestID, cmd.APIKeyID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(entry.Command.RequestFingerprint) != strings.TrimSpace(cmd.RequestFingerprint) || entry.Command.UserID != cmd.UserID {
		return nil, billing.ErrUsageBillingRequestConflict
	}
	if state == "held" && !hasReceipt {
		return nil, ErrSharedUsageHeld
	}
	// Publish the immutable snapshot before funding; recovery can now retry this
	// accepted command if the subsequent financial transaction fails or crashes.
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &entry.Command, nil
}

// commit records the provider observation and receipt inside native funding.
// Unenrolled commands have no queue row and perform no shadow write. The caller
// rolls back the complete financial transaction if either shadow write fails.
//
// Saving a receipt changes recovery from financial replay to idempotent cache
// and analysis repair. A crash after this commit cannot turn those effects
// into a second charge, and later binding edits cannot change this event.
func (j *sharedUsageJournal) commit(ctx context.Context, tx *sql.Tx, cmd *billing.UsageBillingCommand, result *billing.UsageBillingApplyResult) error {
	var payload []byte
	err := tx.QueryRowContext(ctx, `SELECT payload FROM gettok_shared_billing_completions
		WHERE request_id=$1 AND api_key_id=$2 FOR UPDATE`, cmd.RequestID, cmd.APIKeyID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	entry, err := decodeSharedCompletion(payload, cmd.RequestID, cmd.APIKeyID)
	if err != nil {
		return err
	}
	if entry.Command.RequestFingerprint != cmd.RequestFingerprint {
		return billing.ErrUsageBillingRequestConflict
	}
	event, err := entry.event(result)
	if err != nil {
		return err
	}
	if err := j.outbox.InsertTx(ctx, tx, event); err != nil {
		return err
	}
	receipt, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE gettok_shared_billing_completions SET status='settled',result=$3::jsonb,
		attempts=0,lease_until=NULL,next_attempt_at=NOW(),updated_at=NOW(),last_error=NULL
		WHERE request_id=$1 AND api_key_id=$2`, cmd.RequestID, cmd.APIKeyID, string(receipt))
	return err
}

// replayReceipt returns retained funding evidence for a matching native replay.
// A staged historical command has no receipt; remove only that redundant queue
// row after native deduplication established that it was already settled.
func (j *sharedUsageJournal) replayReceipt(ctx context.Context, cmd *billing.UsageBillingCommand, result *billing.UsageBillingApplyResult) (*billing.UsageBillingApplyResult, error) {
	var raw []byte
	err := j.db.QueryRowContext(ctx, `SELECT result FROM gettok_shared_billing_completions
		WHERE request_id=$1 AND api_key_id=$2 AND request_fingerprint=$3`, cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 {
		var receipt billing.UsageBillingApplyResult
		if err := json.Unmarshal(raw, &receipt); err != nil {
			return nil, err
		}
		receipt.Applied = false
		return &receipt, nil
	}
	// Archived deduplication represents completed native work too. Remove its
	// staged replay without creating a provider event for historical usage.
	_, err = j.db.ExecContext(ctx, `DELETE FROM gettok_shared_billing_completions
		WHERE request_id=$1 AND api_key_id=$2 AND request_fingerprint=$3 AND result IS NULL`, cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint)
	return result, err
}

// decodeSharedCompletion checks durable schema and identity before financial
// replay. It keeps typed quantities and rejects mismatched keys, missing
// recording time, payer drift, and unsupported envelope versions.
func decodeSharedCompletion(payload []byte, requestID string, keyID int64) (*sharedUsageCompletion, error) {
	var entry sharedUsageCompletion
	if err := json.Unmarshal(payload, &entry); err != nil {
		return nil, err
	}
	if entry.Version != sharedUsageSchemaVersion || entry.Command.RequestID != requestID || entry.Command.APIKeyID != keyID ||
		entry.Command.RequestFingerprint == "" || entry.Command.UserID <= 0 || entry.Binding.PayerUserID != entry.Command.UserID ||
		entry.Binding.Version <= 0 || entry.RecordedAt.IsZero() {
		return nil, errors.New("invalid shared billing completion evidence")
	}
	for _, ref := range []string{entry.Binding.MerchantRef, entry.Binding.ApplicationRef, entry.Binding.BillingAccountRef, entry.Binding.ExternalCustomerID, entry.Binding.ConnectionRef, entry.Binding.TenantRef, entry.Binding.EnvironmentID} {
		if ref == "" || strings.TrimSpace(ref) != ref || len(ref) > 128 {
			return nil, errors.New("invalid shared billing binding evidence")
		}
	}
	return &entry, nil
}

// event converts accepted native usage and committed allocations into a provider
// observation. Merchant length-prefixing and the API-key-qualified request keep
// otherwise identical account or request references in separate identity scopes.
//
// Amount properties describe native charges and never authorize provider wallet
// mutations. The host sink checks the saved connection reference before sending;
// no current binding lookup changes the event during a retry or recovery.
func (e *sharedUsageCompletion) event(result *billing.UsageBillingApplyResult) (sharedbilling.UsageEvent, error) {
	b, c := e.Binding, e.Command
	accountScope := strconv.Itoa(len(b.MerchantRef)) + ":" + b.MerchantRef + b.BillingAccountRef
	requestScope := strconv.FormatInt(c.APIKeyID, 10) + ":" + c.RequestID
	id, err := sharedbilling.StableUsageEventID(accountScope, b.ApplicationRef, requestScope, sharedUsageEventName, "request_usage")
	if err != nil {
		return sharedbilling.UsageEvent{}, err
	}
	properties := map[string]any{
		"merchant_ref": b.MerchantRef, "mapping_version": b.Version, "provider_connection_ref": b.ConnectionRef,
		"provider_tenant_ref": b.TenantRef, "provider_environment_id": b.EnvironmentID,
		"request_id": c.RequestID, "api_key_id": c.APIKeyID, "payer_user_id": c.UserID, "actor_user_id": c.ActorUserID,
		"request_fingerprint": c.RequestFingerprint, "observation": "legacy_settlement", "model": c.Model,
		"input_tokens": c.InputTokens, "output_tokens": c.OutputTokens, "cache_creation_tokens": c.CacheCreationTokens,
		"cache_read_tokens": c.CacheReadTokens, "image_cache_read_tokens": c.ImageCacheReadTokens,
		"image_count": c.ImageCount, "image_frame_count": c.ImageFrameCount, "service_tier": c.ServiceTier,
		"legacy_subscription_amount_usd": strconv.FormatFloat(result.SubscriptionAmountUSD, 'f', -1, 64),
		"legacy_balance_amount_usd":      strconv.FormatFloat(result.BalanceAmountUSD, 'f', -1, 64),
	}
	if c.TeamID != nil {
		properties["team_id"] = *c.TeamID
	}
	event := sharedbilling.UsageEvent{
		SchemaVersion: sharedbilling.UsageEventSchemaVersion, BillingAccountRef: b.BillingAccountRef,
		ProductID: b.ApplicationRef, ResourceID: "request_usage", EventID: id, EventName: sharedUsageEventName,
		ExternalCustomerID: b.ExternalCustomerID, Timestamp: e.RecordedAt, Source: "gettok-legacy-shadow", Properties: properties,
	}
	return event, event.Validate()
}

// ReplaySharedUsage processes bounded accepted commands and committed receipts.
// Financial retries use native deduplication; reconcile handles only idempotent
// host effects after a receipt proves commit. Nil reconciliation leaves receipts
// pending. Disabled stores return without querying the database.
//
// Expired recovery leases are safe to reclaim because financial effects remain
// transactional and deduplicated. Failed or missing projection repairs receive
// bounded backoff; exhausted attempts stay held with their accepted evidence.
func (r *SettlementStore) ReplaySharedUsage(ctx context.Context, limit int, reconcile SharedUsageReconcile) (int, error) {
	if r == nil || r.sharedUsage == nil {
		return 0, nil
	}
	if limit <= 0 || limit > sharedUsageBatchLimit {
		return 0, errors.New("shared billing recovery batch must be between 1 and 50")
	}
	claims, err := r.sharedUsage.claim(ctx, limit, reconcile != nil)
	if err != nil {
		return 0, err
	}
	var failures []error
	for _, claim := range claims {
		entry, attemptErr := decodeSharedCompletion(claim.Payload, claim.RequestID, claim.APIKeyID)
		if attemptErr == nil && len(claim.Receipt) == 0 {
			_, attemptErr = r.Apply(ctx, &entry.Command)
		} else if attemptErr == nil {
			var receipt billing.UsageBillingApplyResult
			attemptErr = json.Unmarshal(claim.Receipt, &receipt)
			if attemptErr == nil {
				var complete bool
				complete, attemptErr = reconcile(ctx, entry.Command, &receipt)
				if attemptErr == nil && !complete {
					attemptErr = errors.New("shared billing analysis projection is pending")
				}
				if attemptErr == nil {
					var acknowledgement sql.Result
					acknowledgement, attemptErr = r.db.ExecContext(ctx, `UPDATE gettok_shared_billing_completions SET status='done',lease_until=NULL,last_error=NULL,updated_at=NOW()
						WHERE request_id=$1 AND api_key_id=$2 AND status='settled' AND attempts=$3`, claim.RequestID, claim.APIKeyID, claim.Attempts)
					if attemptErr == nil {
						var affected int64
						affected, attemptErr = acknowledgement.RowsAffected()
						if attemptErr == nil && affected != 1 {
							attemptErr = ErrSharedUsageLeaseLost
						}
					}
				}
			}
		}
		if attemptErr != nil {
			failures = append(failures, attemptErr)
			// Releasing this attempt cannot undo a newer lease or committed receipt.
			// An unsuccessful scheduling update leaves the original lease recoverable.
			if err := r.sharedUsage.fail(ctx, claim); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return len(claims), errors.Join(failures...)
}

// claim leases eligible financial work or post-commit receipts atomically.
// Completed receipts remain for exact duplicate responses; held work is excluded
// until explicit reconciliation. Attempt numbers fence subsequent failure updates.
func (j *sharedUsageJournal) claim(ctx context.Context, limit int, includeReceipts bool) ([]sharedUsageClaim, error) {
	rows, err := j.db.QueryContext(ctx, `WITH exhausted_candidates AS MATERIALIZED (
		SELECT request_id,api_key_id FROM gettok_shared_billing_completions
		WHERE attempts >= $3 AND (
			(status='pending' AND next_attempt_at<=NOW())
			OR (status='processing' AND lease_until<=NOW())
			OR (status='settled' AND next_attempt_at<=NOW() AND (lease_until IS NULL OR lease_until<=NOW()))
		) ORDER BY updated_at LIMIT $1 FOR UPDATE SKIP LOCKED
	), exhausted AS (
		UPDATE gettok_shared_billing_completions AS q SET status='held',lease_until=NULL,
			last_error='completion recovery attempts exhausted',updated_at=NOW()
		FROM exhausted_candidates x WHERE q.request_id=x.request_id AND q.api_key_id=x.api_key_id
		RETURNING q.request_id
	), candidates AS (
		SELECT request_id,api_key_id FROM gettok_shared_billing_completions
		WHERE attempts < $3 AND ((status='pending' AND next_attempt_at<=NOW())
		 OR (status='processing' AND lease_until<=NOW())
		 OR ($2 AND status='settled' AND next_attempt_at<=NOW() AND (lease_until IS NULL OR lease_until<=NOW())))
		ORDER BY created_at LIMIT $1 FOR UPDATE SKIP LOCKED
	) UPDATE gettok_shared_billing_completions AS q SET
		status=CASE WHEN q.result IS NULL THEN 'processing' ELSE 'settled' END,
		attempts=q.attempts+1,lease_until=NOW()+INTERVAL '2 minutes',updated_at=NOW()
	FROM candidates c WHERE q.request_id=c.request_id AND q.api_key_id=c.api_key_id
	RETURNING q.request_id,q.api_key_id,q.attempts,q.payload,q.result`, limit, includeReceipts, sharedUsageAttemptLimit)
	if err != nil {
		return nil, err
	}
	// Close before callers start funding transactions on this pool. Scan failures
	// retain recoverable leases and their database error instead of dropping work.
	defer func() { _ = rows.Close() }()
	var claims []sharedUsageClaim
	for rows.Next() {
		var claim sharedUsageClaim
		if err := rows.Scan(&claim.RequestID, &claim.APIKeyID, &claim.Attempts, &claim.Payload, &claim.Receipt); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

// fail delays one fenced attempt and holds exhausted work. The fixed persisted
// diagnostic omits customer identities and provider settings; the caller receives
// the selected operational error without retaining whole command payloads in logs.
func (j *sharedUsageJournal) fail(ctx context.Context, claim sharedUsageClaim) error {
	// Bound exponential seconds below five minutes, avoiding busy retries after
	// storage or projection failures while leaving recovery progress observable.
	delay := min(1<<min(claim.Attempts, 8), 300)
	_, err := j.db.ExecContext(ctx, `UPDATE gettok_shared_billing_completions SET
		status=CASE WHEN attempts >= $4 THEN 'held' WHEN result IS NULL THEN 'pending' ELSE 'settled' END,
		next_attempt_at=NOW()+($5*INTERVAL '1 second'),lease_until=NULL,last_error='completion recovery failed',updated_at=NOW()
		WHERE request_id=$1 AND api_key_id=$2 AND attempts=$3 AND status IN ('processing','settled')
		 AND ((result IS NULL)=$6)`,
		claim.RequestID, claim.APIKeyID, claim.Attempts, sharedUsageAttemptLimit, delay, len(claim.Receipt) == 0)
	if err != nil {
		return fmt.Errorf("shared billing recovery scheduling: %w", err)
	}
	return nil
}

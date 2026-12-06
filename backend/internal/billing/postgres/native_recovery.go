package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/TokenFlux/TokenRouter/internal/billing"
)

// native_recovery.go retains measured completions before their financial write.
// Admission custody already bounds uncertain upstream work; this second phase
// saves the actual command so a process crash cannot lose an observed charge.
// The existing settlement transaction remains the sole financial writer, and
// replay uses its normal operation fingerprint and original paid attribution.
//
// Recovery performs bounded database work without provider calls. Competing
// workers may observe one command, but the existing financial claim deduplicates
// their effects. A failed command stops automatic retries after ten attempts and
// remains held for inspection. Analytical repair reuses the existing usage owner;
// a missing row remains incomplete rather than becoming invented zero usage.

// retainNativeCompletion stores the first immutable measured command before settlement.
// Matching retries read that same snapshot. A conflicting payload cannot replace
// retained cost facts, and unknown admissions never create new financial custody.
//
// This write precedes the ordinary financial transaction, so a subsequent storage
// failure still leaves measured work available after restart. Every retry receives
// the original normalized command. The immutable JSON comparison rejects changed
// cost facts rather than updating the first observation under the same admission.
func (r *SettlementStore) retainNativeCompletion(ctx context.Context, cmd *billing.UsageBillingCommand) (*billing.UsageBillingCommand, error) {
	if cmd.NativeUsage == nil {
		return cmd, nil
	}
	raw, err := json.Marshal(cmd)
	if err != nil {
		return nil, err
	}
	if len(raw) > 1<<20 {
		return nil, billing.ErrNativeAdmissionInvalid
	}
	var saved []byte
	err = r.db.QueryRowContext(ctx, `UPDATE gettok_native_admissions SET
 completion_command=COALESCE(completion_command,$2::jsonb),completion_fingerprint=COALESCE(completion_fingerprint,$3),updated_at=NOW()
 WHERE id=$1 AND user_id=$4 AND api_key_id=$5 AND grant_id=$6 AND cycle_id=$7 AND policy=$8 AND accepted_at=$9
 AND state IN ('accepted','held','settled') AND (completion_command IS NULL OR completion_command=$2::jsonb)
 RETURNING completion_command`, cmd.NativeUsage.AdmissionID, string(raw), cmd.RequestFingerprint, cmd.UserID, cmd.APIKeyID, cmd.NativeUsage.GrantID, cmd.NativeUsage.CycleID, cmd.NativeUsage.Policy, cmd.NativeUsage.AcceptedAt).Scan(&saved)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, billing.ErrUsageBillingRequestConflict
	}
	if err != nil {
		return nil, err
	}
	var retained billing.UsageBillingCommand
	if err = json.Unmarshal(saved, &retained); err != nil {
		return nil, err
	}
	return &retained, nil
}

// RecoverNativeUsage settles retained completions and repairs existing analytics.
// Each pass admits at most twenty-five attempts, and every row stops automatic
// work after ten failures. Financial replay uses the same original command;
// successful repair merely marks the retained observation complete.
//
// Competing workers may select the same row, but each financial attempt retains
// the existing deduplication identity. Analysis must positively confirm repair
// before its observation is marked complete. A missing row or exhausted retry
// budget leaves retained work visible instead of manufacturing an analytical result.
func (r *SettlementStore) RecoverNativeUsage(ctx context.Context, reconcile SharedUsageReconcile) (int, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id,completion_command FROM gettok_native_admissions
 WHERE completion_command IS NOT NULL AND usage_reconciled_at IS NULL AND recovery_attempts<10
 ORDER BY updated_at,id LIMIT 25`)
	if err != nil {
		return 0, err
	}
	// entry associates one retained command with its original admission identity.
	type entry struct {
		id      string                      // retained admission identity
		command billing.UsageBillingCommand // original measured command
	}
	var entries []entry
	for rows.Next() {
		var item entry
		var raw []byte
		if err = rows.Scan(&item.id, &raw); err != nil {
			break
		}
		if err = json.Unmarshal(raw, &item.command); err != nil {
			break
		}
		entries = append(entries, item)
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		return 0, err
	}
	completed := 0
	for _, item := range entries {
		claim, err := r.db.ExecContext(ctx, `UPDATE gettok_native_admissions SET recovery_attempts=recovery_attempts+1,updated_at=NOW() WHERE id=$1 AND usage_reconciled_at IS NULL AND recovery_attempts<10`, item.id)
		if err != nil {
			return completed, err
		}
		count, err := claim.RowsAffected()
		if err != nil {
			return completed, err
		}
		if count == 0 {
			continue
		}
		result, applyErr := r.Apply(ctx, &item.command)
		repaired := false
		if applyErr == nil && reconcile != nil {
			repaired, applyErr = reconcile(ctx, item.command, result)
		}
		if applyErr == nil && repaired {
			_, err = r.db.ExecContext(ctx, `UPDATE gettok_native_admissions SET usage_reconciled_at=NOW(),recovery_error=NULL,updated_at=NOW() WHERE id=$1`, item.id)
			if err != nil {
				return completed, err
			}
			completed++
			continue
		}
		// Fixed diagnostics avoid retaining credentials or database error details.
		// Financially settled rows remain settled while analysis is still missing.
		_, err = r.db.ExecContext(ctx, `UPDATE gettok_native_admissions SET state=CASE WHEN state='settled' THEN state ELSE 'held' END,recovery_error='completion_or_analysis_pending',updated_at=NOW() WHERE id=$1`, item.id)
		if err != nil {
			return completed, err
		}
	}
	return completed, nil
}

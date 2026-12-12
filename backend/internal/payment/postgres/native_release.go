package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_release.go lets an operator release a one-time native purchase whose payment can no
// longer complete, so its payer can buy again. Receipts, transaction holds and the order stay as
// they are, so a later deposit for the released purchase is still held and never granted.

// ReleaseNativeOneTime moves one pending, unknown or held one-time purchase without a paid cycle
// to expired and records the operator and reason in payment_audit_logs in the same transaction.
// It returns the previous state. The payer row is locked first, like every other native writer.
// An unknown purchase returns ErrNativePurchaseNotFound; a recurring, paid or settled purchase,
// a blank or oversized operator (100 runes) or reason (500 runes) returns ErrNativePurchaseConflict.
func ReleaseNativeOneTime(ctx context.Context, db *sql.DB, purchaseID, operator, reason string) (string, error) {
	operator, reason = strings.TrimSpace(operator), strings.TrimSpace(reason)
	if db == nil || purchaseID == "" || operator == "" || len([]rune(operator)) > 100 || reason == "" || len([]rune(reason)) > 500 {
		return "", payment.ErrNativePurchaseConflict
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	var userID, orderID int64
	if err := tx.QueryRowContext(ctx, `SELECT user_id FROM gettok_native_purchases WHERE id=$1`, purchaseID).Scan(&userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", payment.ErrNativePurchaseNotFound
		}
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID); err != nil {
		return "", err
	}
	var state, profile string
	var paid bool
	if err := tx.QueryRowContext(ctx, `SELECT p.order_id,p.state,p.offer->>'profile',
EXISTS(SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id=p.id)
FROM gettok_native_purchases p WHERE p.id=$1 FOR UPDATE`, purchaseID).Scan(&orderID, &state, &profile, &paid); err != nil {
		return "", err
	}
	if profile != "one_time" || paid || (state != "pending" && state != "unknown" && state != "held") {
		return "", payment.ErrNativePurchaseConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET state='expired',updated_at=clock_timestamp() WHERE id=$1`, purchaseID); err != nil {
		return "", err
	}
	detail, err := json.Marshal(map[string]string{"purchase_id": purchaseID, "previous_state": state, "reason": reason})
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO payment_audit_logs(order_id,action,detail,operator) VALUES($1,'NATIVE_PURCHASE_RELEASED',$2,$3)`,
		strconv.FormatInt(orderID, 10), string(detail), operator); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	slog.WarnContext(ctx, "native one-time purchase released by operator", "component", "repository.native_payments",
		"purchase_id", purchaseID, "previous_state", state, "operator", operator)
	return state, nil
}

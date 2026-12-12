package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_release.go lets an operator release a one-time native purchase whose payment can no
// longer complete, so its payer can buy again. Receipts, transaction holds and the order stay as
// they are, so a later deposit for the released purchase is still held and never granted.

// NativeReleaseMigration is the newest migration the release semantics depend on: adverse evidence
// finds a checked-out purchase by its provider transaction and expires it when nothing was paid.
const NativeReleaseMigration = "335_gettok_native_checkout_transaction.sql"

// RequireNativeReleaseSchema confirms that the database already has NativeReleaseMigration without
// applying any migration, so an operator command never changes the schema of a running deployment.
func RequireNativeReleaseSchema(ctx context.Context, db *sql.DB) error {
	var present bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE filename=$1)`, NativeReleaseMigration).Scan(&present); err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("database has no %s; run the release command from the backend release that matches the deployed schema", NativeReleaseMigration)
	}
	return nil
}

// ReleaseNativeOneTime moves one pending, unknown or held one-time purchase without a paid cycle
// to expired and records the operator and reason in payment_audit_logs in the same transaction.
// It returns the previous state. The payer row is locked first, like every other native writer.
// An unknown purchase returns ErrNativePurchaseNotFound; a recurring, paid, already expired or
// otherwise settled purchase, a blank or oversized operator (100 runes) or reason (500 runes), or a
// purchase whose order already has a release audit row returns an error wrapping
// ErrNativePurchaseConflict that names the refusal, and changes nothing.
func ReleaseNativeOneTime(ctx context.Context, db *sql.DB, purchaseID, operator, reason string) (string, error) {
	operator, reason = strings.TrimSpace(operator), strings.TrimSpace(reason)
	if db == nil || purchaseID == "" || operator == "" || len([]rune(operator)) > 100 || reason == "" || len([]rune(reason)) > 500 {
		return "", fmt.Errorf("%w: a purchase id, an operator of at most 100 characters and a reason of at most 500 are required", payment.ErrNativePurchaseConflict)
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
	switch {
	case profile != "one_time":
		return "", fmt.Errorf("%w: purchase %s is not a one-time purchase", payment.ErrNativePurchaseConflict, purchaseID)
	case paid:
		return "", fmt.Errorf("%w: purchase %s already has a paid period", payment.ErrNativePurchaseConflict, purchaseID)
	case state == "expired":
		return "", fmt.Errorf("%w: purchase %s is already expired, released by an operator or expired unpaid by the provider; review its payment_audit_logs rows", payment.ErrNativePurchaseConflict, purchaseID)
	case state != "pending" && state != "unknown" && state != "held":
		return "", fmt.Errorf("%w: purchase %s is %s, only a pending, unknown or held purchase can be released", payment.ErrNativePurchaseConflict, purchaseID, state)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET state='expired',updated_at=clock_timestamp() WHERE id=$1`, purchaseID); err != nil {
		return "", err
	}
	detail, err := json.Marshal(map[string]string{"purchase_id": purchaseID, "previous_state": state, "reason": reason})
	if err != nil {
		return "", err
	}
	// The audit log keeps one release per order, so a second release would lose its operator and reason.
	result, err := tx.ExecContext(ctx, `INSERT INTO payment_audit_logs(order_id,action,detail,operator) VALUES($1,'NATIVE_PURCHASE_RELEASED',$2,$3)
ON CONFLICT (order_id,action) DO NOTHING`, strconv.FormatInt(orderID, 10), string(detail), operator)
	if err != nil {
		return "", err
	}
	if inserted, err := result.RowsAffected(); err != nil {
		return "", err
	} else if inserted != 1 {
		return "", fmt.Errorf("%w: purchase %s was already released once; review its payment_audit_logs row", payment.ErrNativePurchaseConflict, purchaseID)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	slog.WarnContext(ctx, "native one-time purchase released by operator", "component", "repository.native_payments",
		"purchase_id", purchaseID, "previous_state", state, "operator", operator)
	return state, nil
}

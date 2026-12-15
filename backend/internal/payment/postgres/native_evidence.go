package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/lib/pq"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_evidence.go commits native payment receipts with their paid grant or
// retained held disposition. The callback supplies the SDK's original canonical
// bytes and detached digest; this owner never invents another evidence identity.
// An exact repeated delivery reads the existing effect, while conflicting bytes
// remain independently retained and prevent acknowledgment of the conflict.
//
// Financial cycles use provider, merchant and environment independently from SDK
// storage aliases. Each transaction and paid interval funds only its original
// grant. Payer serialization prevents concurrent overlapping grants, including
// late completion after cancellation. Adverse observations hold the matching
// old grant without erasing usage or disabling an unrelated newer paid period.
// Subscription observations update lifecycle only and cannot create allowance.

// nativeReceiptRow retains the original delivery and its committed processing disposition.
type nativeReceiptRow struct {
	message     string // Original SDK message identity.
	digest      string // Original canonical byte digest.
	body        []byte // Unmodified original evidence bytes.
	key         string // Authenticated detached native request.
	disposition string // Committed native processing result.
	reason      string // Retained reconciliation work explanation.
}

// NativeReceiptExport preserves original evidence metadata for cross-owner restore review.
type NativeReceiptExport struct {
	ProducerNamespace string `json:"producerNamespace"` // Original stable SDK namespace.
	MessageID         string `json:"messageId"`         // Original immutable message identity.
	BodyDigest        string `json:"bodyDigest"`        // Original canonical body digest.
	Body              []byte `json:"bodyBase64"`        // Original body; JSON base64 encoding.
	PurchaseKey       string `json:"purchaseKey"`       // Original detached order identity.
	Disposition       string `json:"disposition"`       // Applied, observed or held custody.
	Reason            string `json:"reason"`            // Original held-work reconciliation explanation.
}

// Receive commits original evidence and its native effect before returning an exact ACK.
// An applied or observed receipt also replays the purchase's bounded held renewals that
// later evidence can resolve (replayableReasons), such as one that arrived before its
// initial binding. Each replay owns its transaction; if replay fails, the
// committed original receipt makes the SDK retry harmless. No provider mutation
// occurs here, and every unresolved receipt remains in native custody. Conflicting
// retained bytes return an error even after their conflict is durably committed.
func (s *NativeStore) Receive(ctx context.Context, raw []byte, digest, key string) (payment.NativeEvidenceReceipt, error) {
	result, err := s.receive(ctx, raw, digest, key, nil)
	if err != nil || (result.Disposition != "applied" && result.Disposition != "observed") || key == "" {
		return result, err
	}
	if err := s.ReplayHeld(ctx, key, 32); err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	return result, nil
}

// receive owns one receipt transaction and revisits only explicitly permitted held work.
// New input is digest-checked before SQL. An original applied receipt must still
// have its grant, preventing a partial native restore from acknowledging a
// surviving receipt whose financial effect disappeared. Payer and aggregate locks
// serialize independent deliveries, and rollback covers every failure before the
// receipt and its effect commit together. A detached key that disagrees with an
// already funded transaction becomes a separate conflict, holds the original grant,
// and returns an error so the SDK cannot acknowledge the conflicting revision.
// replayable names the held reasons a replay may apply again; a new delivery passes
// none, so a retained receipt only returns its stored disposition.
func (s *NativeStore) receive(ctx context.Context, raw []byte, digest, key string, replayable []string) (payment.NativeEvidenceReceipt, error) {
	message, err := payment.DecodeNativeEvidence(raw, digest, s.scope, s.producer)
	if err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	if len(key) > 256 {
		return payment.NativeEvidenceReceipt{}, payment.ErrNativeEvidenceInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	// Receipt and financial writes share one transaction, so the callback never acknowledges only half of a native effect.
	defer func() { _ = tx.Rollback() }()
	financial := payment.NativeFinancialScope(message.Scope)
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, nativeAggregateLock(financial, message.Aggregate.Type, message.Aggregate.ID)); err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	purchase, err := s.evidencePurchase(ctx, tx, message, key)
	if err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	detachedKeyConflict := false
	if key != "" {
		transactionPurchase, err := s.evidenceTransactionPurchase(ctx, tx, message)
		if err != nil {
			return payment.NativeEvidenceReceipt{}, err
		}
		detachedKeyConflict = transactionPurchase != nil &&
			(purchase == nil || transactionPurchase.ID != purchase.ID)
		if detachedKeyConflict {
			purchase = transactionPurchase
		}
	}
	if purchase != nil {
		var userID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, purchase.UserID).Scan(&userID); err != nil {
			return payment.NativeEvidenceReceipt{}, err
		}
		purchase, err = scanNativePurchase(tx.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.id=$1 FOR UPDATE`, purchase.ID))
		if err != nil {
			return payment.NativeEvidenceReceipt{}, err
		}
	}
	if detachedKeyConflict {
		var original string
		err := tx.QueryRowContext(ctx, `SELECT message_id FROM gettok_native_payment_receipts
WHERE producer_namespace=$1 AND financial_scope=$2 AND aggregate_type='transaction' AND aggregate_id=$3
AND disposition IN ('applied','observed')
ORDER BY CASE WHEN disposition='applied' THEN 0 ELSE 1 END,created_at,message_id
LIMIT 1 FOR UPDATE`, s.producer, financial, message.Aggregate.ID).Scan(&original)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return payment.NativeEvidenceReceipt{}, err
		}
		if err := s.recordConflict(ctx, tx, message, raw, digest, key, original); err != nil {
			return payment.NativeEvidenceReceipt{}, err
		}
		if original == "" {
			if err := holdNativeTransaction(ctx, tx, financial, message.Aggregate.ID, message.MessageID); err != nil {
				return payment.NativeEvidenceReceipt{}, err
			}
			if purchase != nil {
				if err := holdNativePurchase(ctx, tx, purchase.ID, message.MessageID); err != nil {
					return payment.NativeEvidenceReceipt{}, err
				}
			}
		}
		// Commit the conflict before returning 409 so the SDK retry observes the same hold and cannot overwrite the original receipt.
		if err := tx.Commit(); err != nil {
			return payment.NativeEvidenceReceipt{}, err
		}
		return payment.NativeEvidenceReceipt{}, payment.ErrNativeEvidenceHeld
	}
	insert, err := tx.ExecContext(ctx, `INSERT INTO gettok_native_payment_receipts
(producer_namespace,message_id,body_digest,body,purchase_key,financial_scope,aggregate_type,aggregate_id,revision,disposition,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'received',clock_timestamp()) ON CONFLICT DO NOTHING`, s.producer, message.MessageID, digest, raw, key, financial, message.Aggregate.Type, message.Aggregate.ID, message.Revision)
	if err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	count, err := insert.RowsAffected()
	if err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	if count == 0 {
		var retained nativeReceiptRow
		err = tx.QueryRowContext(ctx, `SELECT message_id,body_digest,body,purchase_key,disposition,reason FROM gettok_native_payment_receipts
WHERE producer_namespace=$1 AND (message_id=$2 OR (financial_scope=$3 AND aggregate_type=$4 AND aggregate_id=$5 AND revision=$6))
ORDER BY message_id LIMIT 1 FOR UPDATE`, s.producer, message.MessageID, financial, message.Aggregate.Type, message.Aggregate.ID, message.Revision).
			Scan(&retained.message, &retained.digest, &retained.body, &retained.key, &retained.disposition, &retained.reason)
		if err != nil {
			return payment.NativeEvidenceReceipt{}, err
		}
		if retained.message != message.MessageID || retained.digest != digest || !bytes.Equal(retained.body, raw) || retained.key != key {
			if err := s.recordConflict(ctx, tx, message, raw, digest, key, retained.message); err != nil {
				return payment.NativeEvidenceReceipt{}, err
			}
			if err := tx.Commit(); err != nil {
				return payment.NativeEvidenceReceipt{}, err
			}
			return payment.NativeEvidenceReceipt{}, payment.ErrNativeEvidenceHeld
		}
		if retained.reason == "evidence_conflict" || retained.reason == "native_restore_gap" {
			return payment.NativeEvidenceReceipt{}, payment.ErrNativeEvidenceHeld
		}
		if retained.disposition == "applied" {
			// An applied transaction funded a paid cycle with its grant, or amended a grant as an upgrade charge.
			var complete bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gettok_native_paid_cycles c JOIN user_subscriptions g ON g.id=c.grant_id
JOIN payment_orders o ON o.id=c.order_id WHERE c.financial_scope=$1 AND c.transaction_ref=$2
AND g.native_paid_cycle_id=c.id AND g.source_order_id=o.id AND o.status='COMPLETED')
OR EXISTS(SELECT 1 FROM gettok_native_plan_changes p JOIN user_subscriptions g ON g.id=p.grant_id
JOIN payment_orders o ON o.id=p.order_id WHERE p.financial_scope=$1 AND p.transaction_ref=$2 AND o.status='COMPLETED')`, financial, message.Aggregate.ID).Scan(&complete); err != nil {
				return payment.NativeEvidenceReceipt{}, err
			}
			if !complete {
				if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_payment_receipts SET disposition='held',reason='native_restore_gap',updated_at=clock_timestamp() WHERE producer_namespace=$1 AND message_id=$2`, s.producer, message.MessageID); err != nil {
					return payment.NativeEvidenceReceipt{}, err
				}
				if err := tx.Commit(); err != nil {
					return payment.NativeEvidenceReceipt{}, err
				}
				return payment.NativeEvidenceReceipt{}, payment.ErrNativeEvidenceHeld
			}
		}
		if retained.disposition != "held" || !slices.Contains(replayable, retained.reason) {
			result := payment.NativeEvidenceReceipt{MessageID: message.MessageID, BodyDigest: digest, Disposition: retained.disposition}
			if purchase != nil {
				result.UserID = purchase.UserID
			}
			return result, tx.Commit()
		}
	}
	disposition, reason, err := s.applyEvidence(ctx, tx, message, purchase, key)
	if err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	if disposition == "applied" && reason == "" && message.Completion != nil {
		// The receipt reason keeps a durable, queryable marker of a grant an operator should look at.
		reason = payment.NativeCollectionMarker(message.Completion.Source)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_payment_receipts SET disposition=$3,reason=$4,updated_at=clock_timestamp()
WHERE producer_namespace=$1 AND message_id=$2`, s.producer, message.MessageID, disposition, reason); err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	settled := ""
	if purchase != nil && disposition == "held" {
		if err := tx.QueryRowContext(ctx, `SELECT state FROM gettok_native_purchases WHERE id=$1`, purchase.ID).Scan(&settled); err != nil {
			return payment.NativeEvidenceReceipt{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return payment.NativeEvidenceReceipt{}, err
	}
	auditNativeEvidence(ctx, message, purchase, disposition, reason, settled)
	result := payment.NativeEvidenceReceipt{MessageID: message.MessageID, BodyDigest: digest, Disposition: disposition}
	if purchase != nil {
		result.UserID = purchase.UserID
	}
	return result, nil
}

// nativeOneTimeAwaitingPayment reports whether evidence belongs to a one-time purchase that is still
// waiting for its own payment: the caller's key names it, or its checkout named the transaction.
// The checkout link only lets adverse evidence hold or release the purchase; a grant needs the key.
func nativeOneTimeAwaitingPayment(p *payment.NativePurchase, message *payment.NativeEvidenceEnvelope, key string) bool {
	if p == nil || p.Catalog.Offer.Profile != "one_time" || (p.State != "pending" && p.State != "unknown" && p.State != "held") {
		return false
	}
	return (key != "" && key == p.RequestKey) ||
		(p.CheckoutTransactionRef != "" && message.Aggregate.Type == "transaction" && message.Aggregate.ID == p.CheckoutTransactionRef)
}

// settleUnpaidOneTime applies adverse evidence to a one-time purchase still waiting for its own payment.
// Evidence that the provider collected nothing releases it as expired, so the payer can buy again; any
// other adverse fact holds it for an operator. A purchase with a paid cycle or conflicting evidence keeps
// its state. An expiry never releases a purchase with an earlier held receipt that may carry collected
// funds, whatever it was held for: it holds that purchase instead, until an operator settles it.
// Receipts and transaction holds stay, so a later deposit is still held and never granted.
func settleUnpaidOneTime(ctx context.Context, tx *sql.Tx, p *payment.NativePurchase, message *payment.NativeEvidenceEnvelope) error {
	unfunded := payment.NativeUnfundedExpiry(message)
	if unfunded {
		funded, err := nativePurchaseHeldFunds(ctx, tx, p, message.Scope)
		if err != nil {
			return err
		}
		unfunded = !funded
	}
	target := "held"
	if unfunded {
		target = "expired"
	}
	result, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases q SET state=$2,updated_at=clock_timestamp()
WHERE q.id=$1 AND (q.state IN ('pending','unknown') OR ($3 AND q.state='held'))
AND NOT EXISTS(SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id=q.id)
AND NOT EXISTS(SELECT 1 FROM gettok_native_payment_receipts r WHERE r.financial_scope=q.financial_scope
AND (r.purchase_key=q.request_key OR (r.aggregate_type='transaction' AND r.aggregate_id=q.checkout_transaction_ref))
AND r.reason IN ('evidence_conflict','native_restore_gap','paid_cycle_conflict'))`, p.ID, target, unfunded)
	if err != nil || !unfunded {
		return err
	}
	// No changed row means the purchase was already settled or a guard above kept it, so there is no
	// release to audit and nothing went wrong.
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return err
	}
	detail, err := json.Marshal(map[string]string{"purchase_id": p.ID, "previous_state": p.State, "reason": "provider expired the payment with nothing received"})
	if err != nil {
		return err
	}
	// One audit row per order: the unique (order_id, action) index keeps the first release when a
	// later expiry of the same order is applied again.
	_, err = tx.ExecContext(ctx, `INSERT INTO payment_audit_logs(order_id,action,detail,operator) VALUES($1,'NATIVE_PURCHASE_EXPIRED_UNPAID',$2,'system')
ON CONFLICT (order_id,action) DO NOTHING`, strconv.FormatInt(p.OrderID, 10), string(detail))
	return err
}

// auditNativeEvidence leaves one warning for each committed outcome an operator must review:
// a grant no crypto paid for, a grant with a surplus or tolerated shortfall, a one-time purchase
// that adverse evidence moved to held or expired, and any other held receipt that may carry money
// the provider collected. A late deposit onto an expired or released purchase changes no state, so
// that last line is its only signal in GetTok, and only when the provider reports the deposit at all:
// NOWPayments notifies the expiry itself, but nothing shows it notifies a deposit that arrives later.
// Log lines carry identifiers only, never amounts or bodies.
func auditNativeEvidence(ctx context.Context, message *payment.NativeEvidenceEnvelope, purchase *payment.NativePurchase, disposition, reason, settled string) {
	attributes := []any{
		"component", "repository.native_payments",
		"transaction_ref", message.Aggregate.ID, "message_id", message.MessageID, "environment", message.Scope.Environment,
	}
	if purchase != nil {
		attributes = append(attributes, "purchase_id", purchase.ID)
	}
	moved := purchase != nil && settled != "" && settled != purchase.State
	switch {
	case disposition == "applied" && message.Completion != nil && payment.NativeSimulatedCollection(message.Completion.Source):
		// Audit every grant that no crypto paid for, so a sandbox flag left on is visible.
		slog.WarnContext(ctx, "native payment granted a sandbox-simulated collection",
			append(attributes, "api_profile", message.Completion.Source.APIProfile)...)
	case disposition == "applied" && message.Completion != nil && payment.NativeCollectionReview(message.Completion.Source) != "":
		slog.WarnContext(ctx, "native payment granted a collection that needs review",
			append(attributes, "review", payment.NativeCollectionReview(message.Completion.Source),
				"api_profile", message.Completion.Source.APIProfile)...)
	case moved && settled == "held":
		slog.WarnContext(ctx, "native purchase held for operator review", append(attributes, "profile", purchase.Catalog.Offer.Profile)...)
	case moved && settled == "expired":
		slog.WarnContext(ctx, "native one-time purchase expired without payment", attributes...)
	case disposition == "held" && nativeHeldFunds(message, reason):
		slog.WarnContext(ctx, "native payment held for review with possibly collected funds", append(attributes, "reason", reason)...)
	case disposition == "held" && purchase == nil && message.Aggregate.Type == "transaction":
		slog.WarnContext(ctx, "native payment evidence held without a matching purchase", append(attributes, "reason", reason)...)
	}
}

// nativeHeldFunds reports whether a held transaction receipt may carry money the provider collected:
// a paid fact, adverse evidence or a revision this backend cannot read, except an expiry with nothing
// received and a renewal that only waits for its initial cycle to be replayed.
func nativeHeldFunds(message *payment.NativeEvidenceEnvelope, reason string) bool {
	if message.Aggregate.Type != "transaction" || reason == "adverse_unfunded" || reason == "awaiting_initial_cycle" {
		return false
	}
	return reason == "unsupported_evidence_revision" || message.Completion != nil || nativeAdverse(message)
}

// nativePurchaseHeldFunds reports whether a held receipt of a one-time purchase, found by its request
// key or by the transaction its checkout named, may carry collected funds. Each retained body is judged
// by nativeHeldFunds, the rule behind the operator warning; a body that no longer decodes counts as funded.
// The receipt being processed is still "received", so only earlier deliveries are considered.
func nativePurchaseHeldFunds(ctx context.Context, tx *sql.Tx, p *payment.NativePurchase, scope payment.NativePaymentScope) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT producer_namespace,body_digest,body,reason FROM gettok_native_payment_receipts
WHERE financial_scope=$1 AND disposition='held' AND aggregate_type='transaction'
AND (purchase_key=$2 OR aggregate_id=NULLIF($3,''))`, payment.NativeFinancialScope(scope), p.RequestKey, p.CheckoutTransactionRef)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var producer, digest, reason string
		var body []byte
		if err := rows.Scan(&producer, &digest, &body, &reason); err != nil {
			return false, err
		}
		retained, err := payment.DecodeNativeEvidence(body, digest, scope, producer)
		if err != nil || nativeHeldFunds(retained, reason) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// evidencePurchase resolves the caller's exact detached request key or an aggregate when no key is available.
// A keyless transaction finds the purchase it funded as a paid cycle or an upgrade charge, or else the one-time
// purchase whose checkout named it; the latter can only be held or released, because applyEvidence grants
// nothing without the caller's key. A supplied key never falls back to a different purchase; receive checks a
// known transaction owner separately.
func (s *NativeStore) evidencePurchase(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, key string) (*payment.NativePurchase, error) {
	var row *sql.Row
	if key != "" {
		row = tx.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.request_key=$1 AND p.financial_scope=$2`, key, payment.NativeFinancialScope(message.Scope))
	} else if message.Aggregate.Type == "transaction" {
		row = tx.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.id=COALESCE(
(SELECT c.purchase_id FROM gettok_native_paid_cycles c WHERE c.financial_scope=$1 AND c.transaction_ref=$2),
(SELECT c.purchase_id FROM gettok_native_plan_changes c WHERE c.financial_scope=$1 AND c.transaction_ref=$2),
(SELECT q.id FROM gettok_native_purchases q WHERE q.financial_scope=$1 AND q.checkout_transaction_ref=$2 AND q.offer->>'profile'='one_time'))`,
			payment.NativeFinancialScope(message.Scope), message.Aggregate.ID)
	} else {
		row = tx.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p WHERE p.financial_scope=$1 AND p.provider_subscription_ref=$2`, payment.NativeFinancialScope(message.Scope), message.Aggregate.ID)
	}
	p, err := scanNativePurchase(row)
	if errors.Is(err, payment.ErrNativePurchaseNotFound) {
		return nil, nil
	}
	return p, err
}

// evidenceTransactionPurchase finds the original native owner of a funded transaction, a paid cycle or an
// upgrade charge. receive uses it only to detect detached-key conflicts; the transaction reference never
// authorizes a grant.
func (s *NativeStore) evidenceTransactionPurchase(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope) (*payment.NativePurchase, error) {
	if message.Aggregate.Type != "transaction" {
		return nil, nil
	}
	p, err := scanNativePurchase(tx.QueryRowContext(ctx, `SELECT `+nativePurchaseColumns+` FROM gettok_native_purchases p
WHERE p.id=COALESCE((SELECT c.purchase_id FROM gettok_native_paid_cycles c WHERE c.financial_scope=$1 AND c.transaction_ref=$2),
(SELECT c.purchase_id FROM gettok_native_plan_changes c WHERE c.financial_scope=$1 AND c.transaction_ref=$2))`, payment.NativeFinancialScope(message.Scope), message.Aggregate.ID))
	if errors.Is(err, payment.ErrNativePurchaseNotFound) {
		return nil, nil
	}
	return p, err
}

// recordConflict retains incoming bytes independently and holds the original affected purchase or grant.
// The original receipt remains immutable except for its held disposition, and the incoming body and detached key
// stay in the conflict table. The caller commits this custody before returning an error, so the SDK keeps the
// conflicting delivery pending for owner reconciliation rather than acknowledging a different purchase identity.
func (s *NativeStore) recordConflict(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, raw []byte, digest, key, original string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO gettok_native_payment_conflicts(producer_namespace,message_id,body_digest,purchase_key,body,reason)
VALUES($1,$2,$3,$4,$5,'evidence_conflict') ON CONFLICT DO NOTHING`, s.producer, message.MessageID, digest, key, raw)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE gettok_native_payment_receipts SET disposition='held',reason='evidence_conflict',updated_at=clock_timestamp() WHERE producer_namespace=$1 AND message_id=$2`, s.producer, original)
	if err != nil {
		return err
	}
	// The original transaction's grant is restricted like any held transaction: a paid
	// cycle's grant, or the grant an upgrade charge amended after its extra is withdrawn.
	var financial, transaction string
	err = tx.QueryRowContext(ctx, `SELECT financial_scope,aggregate_id FROM gettok_native_payment_receipts
WHERE producer_namespace=$1 AND message_id=$2 AND aggregate_type='transaction'`, s.producer, original).Scan(&financial, &transaction)
	if err == nil {
		err = holdNativeTransaction(ctx, tx, financial, transaction, original)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var held string
	err = tx.QueryRowContext(ctx, `SELECT p.id FROM gettok_native_purchases p JOIN gettok_native_payment_receipts r
ON p.request_key=r.purchase_key AND p.financial_scope=r.financial_scope WHERE r.producer_namespace=$1 AND r.message_id=$2`, s.producer, original).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return holdNativePurchase(ctx, tx, held, original)
}

// holdNativePurchase holds a purchase for an operator. Moving it to held stops every grant of the
// purchase, including one created later, from funding usage. Rejected and expired purchases keep their
// state: they fund nothing, and their payer slot was already given back, which native-payments-release
// cannot do a second time. A canceled purchase is held unless held would break the one-live-purchase
// index, because the payer already bought again. That violation would roll back the whole receipt and
// leave the delivery retrying forever, so the savepoint undoes only that move and the purchase stays
// canceled. Its grants are restricted instead, and nativeCanceledReviewHold restricts any later grant
// of it as well. Any other error, including another unique index, still fails the receipt.
func holdNativePurchase(ctx context.Context, tx *sql.Tx, purchaseID, receipt string) error {
	const savepoint = "native_purchase_hold"
	if _, err := tx.ExecContext(ctx, "SAVEPOINT "+savepoint); err != nil {
		return err
	}
	_, held := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET state='held',updated_at=clock_timestamp()
WHERE id=$1 AND state NOT IN ('rejected','expired')`, purchaseID)
	if held != nil && !isUniqueViolation(held, "gettok_native_purchases_one_recurring_payer") {
		return held
	}
	if held != nil {
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+savepoint); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT "+savepoint); err != nil {
		return err
	}
	if held == nil {
		return nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE user_subscriptions g SET refund_hold_operation_id=$2,updated_at=clock_timestamp()
FROM gettok_native_paid_cycles c WHERE c.purchase_id=$1 AND g.id=c.grant_id AND g.refund_hold_operation_id IS NULL`, purchaseID, "payments:"+receipt)
	if err != nil {
		return err
	}
	// Only the delivery that restricts a grant logs, so a conflict the SDK keeps retrying does not
	// repeat the line. A failed commit retries the delivery and can log it once more.
	if restricted, err := result.RowsAffected(); err != nil || restricted == 0 {
		return err
	}
	slog.WarnContext(ctx, "native canceled purchase restricted for operator review", "component", "repository.native_payments",
		"purchase_id", purchaseID, "message_id", receipt)
	return nil
}

// nativeCanceledReviewHold returns the refund hold a new grant of a canceled purchase must carry while
// adverse or conflicting evidence of that purchase is under review, or "" when it needs none. Such a
// purchase stays canceled only because the payer bought again (holdNativePurchase), and a canceled
// purchase can still fund usage, so a renewal fact that arrives later must not create a usable grant.
func nativeCanceledReviewHold(ctx context.Context, tx *sql.Tx, p *payment.NativePurchase, receipt string) (string, error) {
	if p.State != "canceled" {
		return "", nil
	}
	var review bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gettok_native_payment_receipts r
WHERE r.financial_scope=$1 AND r.disposition='held' AND r.reason IN ('adverse_subscription_evidence','evidence_conflict')
AND (r.purchase_key=$2 OR (r.aggregate_type='subscription' AND r.aggregate_id=NULLIF($3,''))))`,
		payment.NativeFinancialScope(p.Scope), p.RequestKey, p.ProviderSubscriptionRef).Scan(&review); err != nil || !review {
		return "", err
	}
	slog.WarnContext(ctx, "native canceled purchase restricted for operator review", "component", "repository.native_payments",
		"purchase_id", p.ID, "message_id", receipt)
	return "payments:" + receipt, nil
}

// isUniqueViolation reports SQLSTATE 23505 raised by the named unique index.
func isUniqueViolation(err error, constraint string) bool {
	pgErr, ok := errors.AsType[*pq.Error](err)
	return ok && pgErr.Code == "23505" && pgErr.Constraint == constraint
}

// nativeAggregateLock names the transaction-scoped advisory lock that serializes all evidence for one
// provider aggregate. SaveCheckout takes the same lock for the transaction a one-time checkout names.
func nativeAggregateLock(financial, aggregateType, id string) string {
	return financial + ":" + aggregateType + ":" + id
}

// holdNativeTransaction restricts the funded grant for its original external transaction.
// When that transaction was an early renewal, its predecessor gets its paid end back.
// When it was an upgrade charge, the grant it amended first loses the unused extra
// allowance (withdrawNativePlanChange) and is then restricted the same way.
func holdNativeTransaction(ctx context.Context, tx *sql.Tx, financial, transaction, receipt string) error {
	if err := withdrawNativePlanChange(ctx, tx, financial, transaction); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE user_subscriptions g SET refund_hold_operation_id=COALESCE(g.refund_hold_operation_id,$3),updated_at=clock_timestamp()
WHERE g.id IN (SELECT c.grant_id FROM gettok_native_paid_cycles c WHERE c.financial_scope=$1 AND c.transaction_ref=$2
UNION ALL SELECT p.grant_id FROM gettok_native_plan_changes p WHERE p.financial_scope=$1 AND p.transaction_ref=$2)`, financial, transaction, "payments:"+receipt)
	if err != nil {
		return err
	}
	return nativeRestorePredecessorEnd(ctx, tx, financial, transaction)
}

// nativeAdverse reports financial restrictions that survive later positive transport observations.
func nativeAdverse(message *payment.NativeEvidenceEnvelope) bool {
	if len(message.Adjustments) > 0 {
		return true
	}
	for _, flag := range message.Flags {
		if flag == "pending_adverse" || flag == "conflict" || flag == "duplicate_payment" || flag == "duplicate_initial_purchase" || flag == "ownership_mismatch" {
			return true
		}
	}
	return false
}

// applyEvidence chooses one native effect while its relevant SQL rows remain locked.
// Verified facts must match the saved order, SDK identity, exact plan price before
// tax and paid period. A paid line whose decoder should report a tax split but did not
// is held as paid_split_missing before its price is checked; other mismatches are
// held as paid_profile_mismatch. Financial unique keys and payer overlap checks prevent another allowance
// when a different message or SDK namespace repeats a funded transaction. Lifecycle
// and unsupported evidence retain custody without issuing quota, while an adverse
// observation cannot be cleared by replaying an earlier positive completion.
//
// With plan changes on, a plan_change completion goes to applyPlanChange; off, it
// stays held as a profile mismatch. An approved proration credit is not adverse
// evidence only when it is Paddle's bounded credit for the unused source plan of a
// granted upgrade (nativeProrationCreditExpected); with plan changes on, one that
// may still belong to an upgrade charge not delivered yet (prorationCreditAwaited)
// is held as plan_change_credit_awaiting_upgrade without restricting the grant, and
// every other adjustment holds. Off, nothing waits, so the replay of a credit that
// started waiting while they were on holds it too. A transaction that paid an upgrade charge cannot pay a
// cycle, and the reverse, so either fact is held as paid_cycle_conflict.
// A paid fact charges and grants the plan cyclePlan picks: the plan paid for now,
// the plan an earlier revision's cycle kept, or, with plan changes on, the pending
// plan at the renewal where it takes effect. That renewal makes the pending plan
// the plan paid for now in the same transaction.
func (s *NativeStore) applyEvidence(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, p *payment.NativePurchase, key string) (string, string, error) {
	financial := payment.NativeFinancialScope(message.Scope)
	if message.EnvelopeVersion != 1 || message.SchemaVersion != 1 {
		return "held", "unsupported_evidence_revision", nil
	}
	credits, err := nativeProrationCreditExpected(ctx, tx, message, p)
	if err != nil {
		return "", "", err
	}
	if !credits && nativeAdverse(message) {
		if s.planChanges {
			awaited, err := s.prorationCreditAwaited(ctx, tx, message, p, key)
			if err != nil {
				return "", "", err
			}
			if awaited {
				return "held", nativeCreditWaitReason, nil
			}
		}
		if message.Aggregate.Type == "subscription" && p != nil {
			return "held", "adverse_subscription_evidence", holdNativePurchase(ctx, tx, p.ID, message.MessageID)
		}
		unfunded := payment.NativeUnfundedExpiry(message)
		if nativeOneTimeAwaitingPayment(p, message, key) {
			// An expired, failed or short payment can never complete this quote, so the purchase stops
			// showing its transfer request and leaves the refresh queue: released when nothing was paid,
			// otherwise held until an operator decides.
			if err := settleUnpaidOneTime(ctx, tx, p, message); err != nil {
				return "", "", err
			}
		}
		reason := "adverse_evidence"
		if unfunded {
			reason = "adverse_unfunded"
		}
		return "held", reason, holdNativeTransaction(ctx, tx, financial, message.Aggregate.ID, message.MessageID)
	}
	if p == nil || key == "" || key != p.RequestKey {
		if message.Completion != nil {
			// A paid fact that names no purchase may be money for one GetTok cannot identify. It keeps its
			// own reason, so rules that pass over routine uncorrelated reads never pass over it.
			return "held", "uncorrelated_paid_evidence", nil
		}
		return "held", "purchase_correlation_unavailable", nil
	}
	if message.Kind == "subscription_complete" {
		if p.Catalog.Offer.Profile != "monthly" {
			return "held", "paid_profile_mismatch", nil
		}
		return s.applyLifecycle(ctx, tx, message, p)
	}
	if message.Kind != "complete" || message.Completion == nil {
		return "held", "unresolved_provider_evidence", nil
	}
	fact := message.Completion
	if fact.Classification == "plan_change" && s.planChanges && p.Catalog.Offer.Profile == "monthly" {
		return s.applyPlanChange(ctx, tx, message, p, credits)
	}
	// A renewal fact can only follow a recurring purchase. On a one-time purchase it is a
	// terminal mismatch, not a renewal waiting for its initial cycle to be replayed later.
	if fact.Classification == "renewal" && p.Catalog.Offer.Profile != "monthly" {
		return "held", "paid_profile_mismatch", nil
	}
	if fact.Classification == "renewal" && p.ProviderSubscriptionRef == "" {
		return "held", "awaiting_initial_cycle", nil
	}
	if payment.NativeSimulatedCollection(fact.Source) && !s.simulated {
		return "held", "simulated_collection_disabled", nil
	}
	paid, switches, held, err := s.cyclePlan(ctx, tx, message, p)
	if err != nil {
		return "", "", err
	}
	if held != "" {
		return "held", held, nil
	}
	cycle, err := s.validateCycle(ctx, tx, message, p, paid, credits)
	if errors.Is(err, payment.ErrNativeEvidenceSplitMissing) {
		return "held", "paid_split_missing", nil
	}
	if errors.Is(err, payment.ErrNativeEvidenceHeld) {
		return "held", "paid_profile_mismatch", nil
	}
	if err != nil {
		return "", "", err
	}
	adverse, err := nativeTransactionAdverse(ctx, tx, financial, cycle.TransactionRef)
	if err != nil {
		return "", "", err
	}
	if adverse {
		return "held", "adverse_evidence", holdNativeTransaction(ctx, tx, financial, cycle.TransactionRef, message.MessageID)
	}
	// A transaction that paid an upgrade charge never pays a cycle as well.
	if _, upgrade, err := nativeTransactionPaidAs(ctx, tx, financial, cycle.TransactionRef); err != nil || upgrade {
		if err != nil {
			return "", "", err
		}
		return "held", "paid_cycle_conflict", holdNativeTransaction(ctx, tx, financial, cycle.TransactionRef, message.MessageID)
	}
	var priorID, priorTransaction, priorPurchase string
	var priorStart, priorEnd time.Time
	var priorGrant sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT id,transaction_ref,purchase_id,starts_at,ends_at,grant_id FROM gettok_native_paid_cycles
WHERE financial_scope=$1 AND (transaction_ref=$2 OR (provider_subscription_ref=$3 AND starts_at=$4) OR id=$5) ORDER BY id LIMIT 1 FOR UPDATE`, financial, cycle.TransactionRef, cycle.ProviderSubscriptionRef, cycle.StartsAt, cycle.CycleID).
		Scan(&priorID, &priorTransaction, &priorPurchase, &priorStart, &priorEnd, &priorGrant)
	if err == nil {
		if priorID == cycle.CycleID && priorTransaction == cycle.TransactionRef && priorPurchase == p.ID && priorStart.Equal(cycle.StartsAt) && priorEnd.Equal(cycle.EndsAt) && priorGrant.Valid {
			return "applied", "", nil
		}
		if fact.Classification == "one_time" && priorPurchase == p.ID && priorTransaction != cycle.TransactionRef {
			return "held", "duplicate_payment", nil
		}
		if err := holdNativeTransaction(ctx, tx, financial, priorTransaction, message.MessageID); err != nil {
			return "", "", err
		}
		return "held", "paid_cycle_conflict", nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if fact.Classification == "one_time" && p.State != "pending" && p.State != "unknown" {
		return "held", "late_one_time_payment", nil
	}
	// A one-time purchase is paid only by the transaction its checkout named. The SDK already binds the
	// fixed quote to that payment; this check keeps any other transaction, such as a repeated deposit that
	// NOWPayments reports as a payment of its own, from granting the period if that binding ever regresses.
	if fact.Classification == "one_time" && p.CheckoutTransactionRef != "" && cycle.TransactionRef != p.CheckoutTransactionRef {
		return "held", "checkout_transaction_mismatch", nil
	}
	var overlap bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_subscriptions WHERE user_id=$1 AND native_paid_cycle_id IS NOT NULL
AND starts_at<$3 AND expires_at>$2)`, p.UserID, cycle.StartsAt, cycle.EndsAt).Scan(&overlap); err != nil {
		return "", "", err
	}
	// An early renewal of the same subscription is the only overlap that can
	// still be granted. Its predecessor grant ends at the renewal start only after
	// the successor paid cycle exists, because the database guard requires it.
	var predecessor *nativeEarlyRenewal
	if overlap {
		predecessor, err = nativeEarlyRenewalPredecessor(ctx, tx, p, cycle, fact.Classification)
		if err != nil {
			return "", "", err
		}
		if predecessor == nil {
			return "held", "overlapping_paid_period", nil
		}
	}
	var initialApplied bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gettok_native_paid_cycles WHERE purchase_id=$1 AND order_id=$2)`, p.ID, p.OrderID).Scan(&initialApplied); err != nil {
		return "", "", err
	}
	if initialApplied && (fact.Classification == "initial" || fact.Classification == "one_time") {
		return "held", "duplicate_initial_purchase", nil
	}
	orderID := p.OrderID
	if fact.Classification == "renewal" {
		orderID, err = createNativeOrder(ctx, tx, p.UserID, paid, paid.ExpectedMinorUnits, cycle.CycleID, "COMPLETED", cycle.TransactionRef, &cycle.EndsAt)
		if err != nil {
			return "", "", err
		}
	} else {
		result, err := tx.ExecContext(ctx, `UPDATE payment_orders SET status='COMPLETED',payment_trade_no=$2,paid_at=clock_timestamp(),completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 AND user_id=$3 AND order_type='native_recurring'`, orderID, cycle.TransactionRef, p.UserID)
		if err != nil {
			return "", "", err
		}
		if changed, err := result.RowsAffected(); err != nil || changed != 1 {
			return "", "", payment.ErrNativePurchaseConflict
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,order_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,minor_units)
VALUES($1,$2,$3,$4,NULLIF($5,''),$6,$7,$8,$9)`, cycle.CycleID, p.ID, orderID, financial, cycle.ProviderSubscriptionRef, cycle.TransactionRef, cycle.StartsAt, cycle.EndsAt, cycle.MinorUnits); err != nil {
		return "", "", err
	}
	if predecessor != nil {
		if err := nativeSetGrantEnd(ctx, tx, predecessor.grant, predecessor.cycle, cycle.StartsAt); err != nil {
			return "", "", err
		}
	}
	terms, err := json.Marshal(paid.Terms)
	if err != nil {
		return "", "", err
	}
	restriction, err := nativeCanceledReviewHold(ctx, tx, p, message.MessageID)
	if err != nil {
		return "", "", err
	}
	var grantID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,monthly_window_start,
daily_limit_usd,weekly_limit_usd,monthly_limit_usd,source_order_id,native_paid_cycle_id,funding_policy,paid_terms,refund_hold_operation_id)
VALUES($1,$2,$3,$4,'active',$3,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,'')) RETURNING id`, p.UserID, paid.PlanID, cycle.StartsAt, cycle.EndsAt,
		paid.DailyLimitUSD, paid.WeeklyLimitUSD, paid.AllowanceUSD, orderID, cycle.CycleID, billing.NativeSubscriptionOnlyV1, terms, restriction).Scan(&grantID); err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_paid_cycles SET grant_id=$2 WHERE id=$1`, cycle.CycleID, grantID); err != nil {
		return "", "", err
	}
	if p.PendingCatalog != nil && fact.Classification == "renewal" {
		if err := settlePendingPlan(ctx, tx, p, cycle.StartsAt, switches); err != nil {
			return "", "", err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gettok_native_purchases SET sdk_intent_id=COALESCE(sdk_intent_id,$2),sdk_binding_id=COALESCE(sdk_binding_id,NULLIF($3,'')),
provider_subscription_ref=COALESCE(provider_subscription_ref,NULLIF($4,'')),state=CASE WHEN state IN ('pending','unknown') THEN 'active' ELSE state END,
updated_at=clock_timestamp() WHERE id=$1`, p.ID, cycle.SDKIntentID, cycle.BindingID, cycle.ProviderSubscriptionRef); err != nil {
		return "", "", err
	}
	return "applied", "", nil
}

// validateCycle keeps period authority in the native receipt transaction.
// Recurring evidence uses the provider's observed paid line; the manual one-time profile uses the first retained receipt time.
// A purchase bought in advance starts where the period it renews ends, or at the receipt time when that period
// already ended, so paying early neither shortens the running period nor leaves a gap. Its months count from
// the first period of the unbroken chain, found by walking renews_purchase_id while each period starts exactly
// where its predecessor ends, so month-end clamping does not drift. The walk is bounded at 120 periods.
// A later revision or restored producer reuses the existing paid cycle start, never the current clock.
// The fact must pay for paid, the plan cyclePlan picked. credits admits approved proration credits.
func (s *NativeStore) validateCycle(ctx context.Context, tx *sql.Tx, message *payment.NativeEvidenceEnvelope, p *payment.NativePurchase, paid payment.NativeCatalogOffer, credits bool) (*payment.NativeValidatedCycle, error) {
	expected := payment.NativePaymentExpectation{
		UserID: p.UserID, Offer: paid.Offer,
		ExpectedMinorUnits: paid.ExpectedMinorUnits, SDKIntentID: p.SDKIntentID, SDKBindingID: p.SDKBindingID, ProviderSubscriptionRef: p.ProviderSubscriptionRef,
		SimulatedCollection: s.simulated, ProrationCredits: credits,
	}
	if p.Catalog.Offer.Profile != "one_time" {
		return payment.ValidateNativeCycle(message, expected)
	}
	var start time.Time
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(
(SELECT starts_at FROM gettok_native_paid_cycles WHERE purchase_id=$1 AND provider_subscription_ref IS NULL),
(SELECT GREATEST(r.created_at,COALESCE((SELECT c.ends_at FROM gettok_native_purchases n JOIN gettok_native_paid_cycles c ON c.purchase_id=n.renews_purchase_id
WHERE n.id=$1 AND c.provider_subscription_ref IS NULL),r.created_at))
FROM gettok_native_payment_receipts r WHERE r.producer_namespace=$2 AND r.message_id=$3))`,
		p.ID, s.producer, message.MessageID).Scan(&start); err != nil {
		return nil, err
	}
	var anchor time.Time
	if err := tx.QueryRowContext(ctx, `WITH RECURSIVE chain(renews,starts_at,depth) AS (
SELECT q.renews_purchase_id,$2::timestamptz,0 FROM gettok_native_purchases q WHERE q.id=$1
UNION ALL
SELECT q.renews_purchase_id,c.starts_at,chain.depth+1 FROM chain JOIN gettok_native_purchases q ON q.id=chain.renews
JOIN gettok_native_paid_cycles c ON c.purchase_id=q.id AND c.provider_subscription_ref IS NULL
WHERE c.ends_at=chain.starts_at AND chain.depth<120)
SELECT starts_at FROM chain ORDER BY depth DESC LIMIT 1`, p.ID, start).Scan(&anchor); err != nil {
		return nil, err
	}
	return payment.ValidateNativeOneTimeCycle(message, expected, p.ID, start, anchor)
}

// replayableReasons lists the held reasons that later evidence of the same purchase
// can resolve. A renewal that arrived before its original paid binding waits for
// it. With plan changes on, Paddle may also deliver a change's charges out of
// order: a renewal at a requested target price waits for the upgrade charge or the
// lifecycle confirmation that explains it, a renewal at the plan paid for now
// waits for the confirmed cancel of a pending downgrade, an upgrade charge from
// the target of an earlier upgrade waits for that upgrade's charge, and Paddle's
// proration credit for the old plan waits for the upgrade charge it belongs to. A
// price no request names stays held for an operator. With plan changes off, a
// waiting credit is left to ExpireCreditWaits, which keeps its deadline.
func (s *NativeStore) replayableReasons() []string {
	if s.planChanges {
		return []string{
			"awaiting_initial_cycle", "plan_change_unconfirmed", "plan_change_pending_mismatch", "plan_change_awaiting_source",
			nativeCreditWaitReason,
		}
	}
	return []string{"awaiting_initial_cycle"}
}

// ReplayHeld revisits bounded renewals whose held reason later evidence of the
// same purchase can resolve (replayableReasons). It never automatically revisits
// adverse, conflicting or unsupported evidence. Operators can call this owner
// capability after restoring custody; the original bytes and detached purchase
// key remain the only replay authority.
func (s *NativeStore) ReplayHeld(ctx context.Context, key string, limit int) error {
	if limit < 1 || limit > 100 {
		return payment.ErrNativeEvidenceInvalid
	}
	replayable := s.replayableReasons()
	_, err := s.replayReceipts(ctx, replayable, false, `SELECT message_id,body,body_digest,purchase_key FROM gettok_native_payment_receipts
WHERE producer_namespace=$1 AND disposition='held' AND reason=ANY($4) AND ($2='' OR purchase_key=$2)
ORDER BY created_at,message_id LIMIT $3`, s.producer, key, limit, pq.Array(replayable))
	return err
}

// ExpireCreditWaits replays at most limit receipts held as
// plan_change_credit_awaiting_upgrade that were first received more than
// payment.NativePlanChangeConfirmWindow ago, least recently touched first, and
// returns how many it replayed. A receipt whose replay fails is touched, so the
// next call tries it after the others: receipts that keep failing cannot fill
// every call and keep newer credits from their deadline. No
// upgrade charge can explain such a credit any more, so unless a granted upgrade
// already does, the replay holds it as adverse evidence and restricts the grant its
// transaction funded. A periodic worker calls it, so the deadline holds even when
// no later receipt of the purchase replays the credit. It works the same with plan
// changes off: a credit that started waiting while they were on keeps its
// deadline, and its replay skips the wait (applyEvidence) and holds it.
func (s *NativeStore) ExpireCreditWaits(ctx context.Context, limit int) (int, error) {
	if limit < 1 || limit > 100 {
		return 0, payment.ErrNativeEvidenceInvalid
	}
	return s.replayReceipts(ctx, []string{nativeCreditWaitReason}, true, `SELECT message_id,body,body_digest,purchase_key FROM gettok_native_payment_receipts
WHERE producer_namespace=$1 AND disposition='held' AND reason=$4
AND created_at<=clock_timestamp()-make_interval(secs=>$2::double precision) ORDER BY updated_at,message_id LIMIT $3`,
		s.producer, payment.NativePlanChangeConfirmWindow.Seconds(), limit, nativeCreditWaitReason)
}

// replayReceipts reads the message ID, original bytes and key of the held receipts
// query selects, then replays each in its own receipt transaction, applying it
// again only while its reason is still in replayable. A failed replay does not stop
// the rest, so one receipt that keeps failing cannot keep the newer ones in the
// batch from their replay. With touch, a failed receipt that is still held for a
// replayable reason gets updated_at set to now, so a query ordered by updated_at
// tries it after the others next time. The result counts the successful replays
// and joins every failure. Only the end of ctx stops the batch early.
func (s *NativeStore) replayReceipts(ctx context.Context, replayable []string, touch bool, query string, args ...any) (int, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	// pendingReceipt keeps each original held message intact across export and a separately owned replay transaction.
	type pendingReceipt struct {
		message string // Receipt message ID.
		raw     []byte // Original canonical body bytes.
		digest  string // Original canonical body digest.
		key     string // Original detached request identity.
	}
	var pending []pendingReceipt
	for rows.Next() {
		var item pendingReceipt
		if err := rows.Scan(&item.message, &item.raw, &item.digest, &item.key); err != nil {
			return 0, errors.Join(err, rows.Close())
		}
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		return 0, errors.Join(err, rows.Close())
	}
	// Release the export cursor before replay acquires independent transactions from the same bounded database pool used by custody.
	if err := rows.Close(); err != nil {
		return 0, err
	}
	replayed := 0
	var failures []error
	for _, item := range pending {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if _, err := s.receive(ctx, item.raw, item.digest, item.key, replayable); err != nil {
			failures = append(failures, err)
			if touch {
				if _, touchErr := s.db.ExecContext(ctx, `UPDATE gettok_native_payment_receipts SET updated_at=clock_timestamp()
WHERE producer_namespace=$1 AND message_id=$2 AND disposition='held' AND reason=ANY($3)`, s.producer, item.message, pq.Array(replayable)); touchErr != nil {
					failures = append(failures, touchErr)
				}
			}
			continue
		}
		replayed++
	}
	return replayed, errors.Join(failures...)
}

// ExportReceipts returns a bounded immutable page for restore comparison and owner replay.
// Continue with the last message ID until a short page is returned. Digest-chain
// calculation stays with the public SDK recovery API, while native export preserves
// original bytes and each applied, observed or held disposition.
func (s *NativeStore) ExportReceipts(ctx context.Context, after string, limit int) ([]NativeReceiptExport, error) {
	if limit < 1 || limit > 100 {
		return nil, payment.ErrNativeEvidenceInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT producer_namespace,message_id,body_digest,body,purchase_key,disposition,reason
FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id>$2 ORDER BY message_id LIMIT $3`, s.producer, after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]NativeReceiptExport, 0)
	for rows.Next() {
		var item NativeReceiptExport
		if err := rows.Scan(&item.ProducerNamespace, &item.MessageID, &item.BodyDigest, &item.Body, &item.PurchaseKey, &item.Disposition, &item.Reason); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

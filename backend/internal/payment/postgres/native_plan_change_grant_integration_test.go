//go:build integration

package postgres

import (
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
)

// native_plan_change_grant_integration_test.go grants upgrade charges against the
// migrated PostgreSQL schema through the production evidence receiver. Each case
// buys the fixture's lite plan, records the upgrade through the production service
// and a scripted host, then delivers the SDK's plan_change fact, so the amended
// grant, its order, the plan change row and every hold are read back from the
// database rather than from the Go values that wrote them.

// nativePlanChangeGrant is one native grant as the amendment and withdrawal change it.
type nativePlanChangeGrant struct {
	limit string // Monthly limit as exact decimal text.
	daily string // Daily limit as decimal text, empty without one.
	plan  int64  // Subscription plan row the grant names.
	offer string // Offer of the paid terms the grant carries.
	hold  string // Refund hold operation, empty while usable.
	cycle string // Paid cycle that funded the grant.
	ends  string // Grant end as text, the paid cycle end.
}

// openPlanChanges replaces the fixture store with one that grants plan_change
// charges, the store GetTok composes when native_payments.plan_changes is on.
func (f *nativeFinancialFixture) openPlanChanges(t *testing.T) {
	t.Helper()
	store, err := NewNativeStore(f.db, f.scope, f.producer, WithPlanChanges())
	if err != nil {
		t.Fatal(err)
	}
	f.store = store
}

// upgradeFact returns one revision of the plan_change fact paid by the payer's
// transaction index: an upgrade from source to target at rate for the rest of the
// paid period, from starts to ends. charge is the target line without tax; credit,
// when set, is the negative line for the unused source plan; the total is their sum.
func (f *nativeFinancialFixture) upgradeFact(t *testing.T, index int, revision int64, source, target payment.NativeCatalogOffer, rate, charge, credit string, starts, ends time.Time) *payment.NativeEvidenceEnvelope {
	t.Helper()
	message := f.complete(t, index, revision)
	fact := message.Completion
	zero := payment.NativeMoney{Currency: "USD", MinorUnits: "0"}
	line := func(minor string) (payment.NativeMoney, *payment.NativeLineBreakdown, int64) {
		value, err := strconv.ParseInt(minor, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		money := payment.NativeMoney{Currency: "USD", MinorUnits: minor}
		return money, &payment.NativeLineBreakdown{Subtotal: money, Discount: zero, Tax: zero}, value
	}
	amount, split, total := line(charge)
	fact.Classification, fact.Offer = "plan_change", target.Offer
	fact.Lines = []payment.NativeCompletionLine{{
		ProviderLineRef: "line-upgrade", BenefitSlotID: "native_allowance", Amount: amount, Breakdown: split, Quantity: 1,
		Period: &payment.NativePaidInterval{StartsAt: starts.UTC().Format(time.RFC3339Nano), EndsAt: ends.UTC().Format(time.RFC3339Nano)},
	}}
	fact.PlanChange = &payment.NativePlanChangeFact{OperationID: "operation-" + fact.TransactionRef, SourceOffer: source.Offer, Rate: rate}
	if credit != "" {
		credited, creditSplit, value := line(credit)
		fact.PlanChange.Credit = &payment.NativePlanChangeCredit{ProviderLineRef: "line-credit", BenefitSlotID: "native_allowance", Amount: credited, Breakdown: creditSplit}
		total += value
	}
	fact.Total = payment.NativeMoney{Currency: "USD", MinorUnits: strconv.FormatInt(total, 10)}
	return message
}

// periodFact returns one revision of the initial fact that pays the purchased plan
// for the month that ends at ends, with tax minor units added on top of its price.
func (f *nativeFinancialFixture) periodFact(t *testing.T, revision int64, ends time.Time, tax string) *payment.NativeEvidenceEnvelope {
	t.Helper()
	message := f.complete(t, 0, revision)
	fact := message.Completion
	split := *fact.Lines[0].Breakdown
	price, err := strconv.ParseInt(split.Subtotal.MinorUnits, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	levy, err := strconv.ParseInt(tax, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	paid := payment.NativeMoney{Currency: "USD", MinorUnits: strconv.FormatInt(price+levy, 10)}
	split.Tax = payment.NativeMoney{Currency: "USD", MinorUnits: tax}
	fact.Total, fact.Lines[0].Amount, fact.Lines[0].Breakdown = paid, paid, &split
	fact.Lines[0].Period = &payment.NativePaidInterval{StartsAt: ends.AddDate(0, -1, 0).UTC().Format(time.RFC3339Nano), EndsAt: ends.UTC().Format(time.RFC3339Nano)}
	return message
}

// prorationCredit returns the approved proration credit Paddle books on transaction
// for the unused part of the plan it paid for, in minor units including tax.
func prorationCredit(transaction, minor string) json.RawMessage {
	return json.RawMessage(`{"kind":"adjustment","adjustmentRef":"adj_` + transaction + `","transactionRef":"` + transaction + `",` +
		`"version":"2026-12-13T10:00:00.000000Z","action":"credit","status":"approved","type":"partial","amount":{"currency":"USD","minorUnits":"` + minor + `"},` +
		`"allocations":[{"providerLineRef":"line-initial","amount":{"currency":"USD","minorUnits":"` + minor + `"},"type":"proration"}]}`)
}

// requestUpgrade asks the production service for an upgrade to target under key and
// requires the scripted host's immediate prorated billing.
func (f *nativeFinancialFixture) requestUpgrade(t *testing.T, service *payment.NativeRecurring, target, key string) {
	t.Helper()
	outcome, err := service.ChangePlan(f.ctx, f.purchase.UserID, target, key)
	if err != nil || outcome != (payment.NativePlanChange{State: "succeeded", Billing: "prorated_now"}) {
		t.Fatalf("upgrade to %s: %+v %v", target, outcome, err)
	}
}

// grantFrom reads the payer's native grant that starts at starts.
func (f *nativeFinancialFixture) grantFrom(t *testing.T, starts time.Time) nativePlanChangeGrant {
	t.Helper()
	var grant nativePlanChangeGrant
	if err := f.db.QueryRowContext(f.ctx, `SELECT monthly_limit_usd::text,COALESCE(daily_limit_usd::text,''),plan_id,paid_terms->>'offerId',
COALESCE(refund_hold_operation_id,''),native_paid_cycle_id,expires_at::text FROM user_subscriptions WHERE user_id=$1 AND starts_at=$2`, f.purchase.UserID, starts).
		Scan(&grant.limit, &grant.daily, &grant.plan, &grant.offer, &grant.hold, &grant.cycle, &grant.ends); err != nil {
		t.Fatal(err)
	}
	return grant
}

// planChanges counts the payer's granted upgrade charges whose completed order
// recorded amount minor units for the transaction that paid them. Fixture charges
// carry no tax, so the order amount is also the collected total.
func (f *nativeFinancialFixture) planChanges(t *testing.T, total string) (int, int) {
	t.Helper()
	var all, paid int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*),count(*) FILTER (WHERE o.status='COMPLETED' AND o.amount*100=$2::numeric AND o.payment_trade_no=c.transaction_ref)
FROM gettok_native_plan_changes c JOIN payment_orders o ON o.id=c.order_id WHERE c.purchase_id=$1`, f.purchase.ID, total).Scan(&all, &paid); err != nil {
		t.Fatal(err)
	}
	return all, paid
}

// TestNativePaymentsPlanChangeUpgradeAmendsTheCurrentGrant upgrades at the start, in
// the middle and 31 minutes before the renewal. Each charge raises the current grant
// by the allowance difference times Paddle's rate, rounded down to eight decimals,
// and switches its plan, terms and daily limit to the target, while its end and paid
// cycle stay. The prorated prices become one completed order, without the tax a
// charge adds on top, its row keeps the collected total with that tax, and a
// repeated or revised delivery of the same charge changes nothing.
func TestNativePaymentsPlanChangeUpgradeAmendsTheCurrentGrant(t *testing.T) {
	vectors := map[string]struct {
		remaining            time.Duration // Time left in the paid period.
		rate, charge, credit string        // Paddle's rate and the proration lines.
		limit, total         string        // Expected monthly limit and order amount.
		tax, collected       string        // Tax on top of the charge line, if any, and the collected total.
	}{
		"start":  {27 * 24 * time.Hour, "0.9", "1800", "-900", "28.00000000", "900", "", "900"},
		"middle": {15 * 24 * time.Hour, "0.5", "1000", "-500", "20.00000000", "500", "", "500"},
		"late":   {31 * time.Minute, "0.000694444444444444", "1", "", "10.01388888", "1", "", "1"},
		"taxed":  {15 * 24 * time.Hour, "0.5", "1000", "-500", "20.00000000", "500", "200", "700"},
	}
	for name, v := range vectors {
		t.Run(name, func(t *testing.T) {
			f, plans := newNativePlanChangeFixture(t)
			f.openPlanChanges(t)
			now := time.Now().UTC().Truncate(time.Microsecond)
			ends := now.Add(v.remaining)
			f.activateUntil(t, ends)
			starts := ends.AddDate(0, -1, 0)
			before := f.grantFrom(t, starts)
			service := f.planService(t, plans, newPlanHost(plans), true)
			f.requestUpgrade(t, service, "monthly-std", "upgrade-request-"+name)
			// deliver returns a revision of the charge, with v.tax added on top of its line.
			deliver := func(revision int64) *payment.NativeEvidenceEnvelope {
				message := f.upgradeFact(t, 5, revision, f.purchase.Catalog, plans.std, v.rate, v.charge, v.credit, now, ends)
				if v.tax != "" {
					charge, chargeErr := strconv.ParseInt(v.charge, 10, 64)
					tax, taxErr := strconv.ParseInt(v.tax, 10, 64)
					if chargeErr != nil || taxErr != nil {
						t.Fatal(chargeErr, taxErr)
					}
					line := &message.Completion.Lines[0]
					split := *line.Breakdown
					split.Tax = payment.NativeMoney{Currency: "USD", MinorUnits: v.tax}
					line.Amount, line.Breakdown = payment.NativeMoney{Currency: "USD", MinorUnits: strconv.FormatInt(charge+tax, 10)}, &split
					message.Completion.Total.MinorUnits = v.collected
				}
				return message
			}
			upgrade := deliver(1)
			if receipt := f.receive(t, upgrade); receipt.Disposition != "applied" {
				t.Fatalf("upgrade disposition %q", receipt.Disposition)
			}
			after := f.grantFrom(t, starts)
			if after.limit != v.limit || after.daily != "15.00000000" || after.plan != plans.std.PlanID || after.offer != "monthly-std" ||
				after.hold != "" || after.cycle != before.cycle || after.ends != before.ends {
				t.Fatalf("amended grant %+v from %+v", after, before)
			}
			if all, paid := f.planChanges(t, v.total); all != 1 || paid != 1 {
				t.Fatalf("%d plan change rows, %d with the expected order", all, paid)
			}
			var collected string
			if err := f.db.QueryRowContext(f.ctx, `SELECT minor_units FROM gettok_native_plan_changes WHERE purchase_id=$1`, f.purchase.ID).Scan(&collected); err != nil || collected != v.collected {
				t.Fatalf("plan change row collected %q %v, want %s", collected, err, v.collected)
			}
			current, err := service.Current(f.ctx, f.purchase.UserID)
			if err != nil || current.PaidPlan().Offer.OfferID != "monthly-std" || current.PlanChange == nil || current.PlanChange.State != "succeeded" {
				t.Fatalf("current purchase after the upgrade %+v %v", current, err)
			}
			if receipt := f.receive(t, upgrade); receipt.Disposition != "applied" {
				t.Fatalf("repeated delivery disposition %q", receipt.Disposition)
			}
			revised := deliver(2)
			if receipt := f.receive(t, revised); receipt.Disposition != "applied" {
				t.Fatalf("revised delivery disposition %q", receipt.Disposition)
			}
			if again := f.grantFrom(t, starts); again != after {
				t.Fatalf("a repeated charge changed the grant to %+v", again)
			}
			if all, _ := f.planChanges(t, v.total); all != 1 {
				t.Fatalf("a repeated charge stored %d plan change rows", all)
			}
		})
	}
}

// TestNativePaymentsPlanChangeSecondUpgradeAndRenewal upgrades twice in one period,
// the second time from the plan the first upgrade paid for, so the grant gets both
// extras. Paddle's proration credits on the transactions that paid the period and the
// first upgrade do not hold them, and the next renewal charges and grants the last
// upgrade's plan in full.
func TestNativePaymentsPlanChangeSecondUpgradeAndRenewal(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	initial := f.activateUntil(t, ends)
	starts := ends.AddDate(0, -1, 0)
	service := f.planService(t, plans, newPlanHost(plans), true)
	f.requestUpgrade(t, service, "monthly-std", "first-upgrade-request")
	if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
		t.Fatalf("first upgrade disposition %q", receipt.Disposition)
	}
	// Lite costs 1000 without tax and was upgraded at 0.5, so 500 is the whole credit.
	credited := f.complete(t, 0, 2)
	credited.Completion.Lines[0].Period = initial.Completion.Lines[0].Period
	credited.Adjustments = []json.RawMessage{prorationCredit(credited.Aggregate.ID, "500")}
	if receipt := f.receive(t, credited); receipt.Disposition != "applied" {
		t.Fatalf("proration credit on the period's transaction: disposition %q", receipt.Disposition)
	}
	f.requestUpgrade(t, service, "monthly-max", "second-upgrade-request")
	later := now.Add(time.Hour)
	if receipt := f.receive(t, f.upgradeFact(t, 6, 1, plans.std, plans.max, "0.4", "1600", "-800", later, ends)); receipt.Disposition != "applied" {
		t.Fatalf("second upgrade disposition %q", receipt.Disposition)
	}
	// The second upgrade credits the unused Standard part, 2000 at 0.4, on the first upgrade's transaction.
	recredited := f.upgradeFact(t, 5, 2, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
	recredited.Adjustments = []json.RawMessage{prorationCredit(recredited.Aggregate.ID, "800")}
	if receipt := f.receive(t, recredited); receipt.Disposition != "applied" {
		t.Fatalf("proration credit on the first upgrade's transaction: disposition %q", receipt.Disposition)
	}
	// 10 purchased, plus (30-10)*0.5 and (60-30)*0.4.
	if grant := f.grantFrom(t, starts); grant.limit != "32.00000000" || grant.plan != plans.max.PlanID || grant.daily != "30.00000000" || grant.hold != "" {
		t.Fatalf("grant after two upgrades %+v", grant)
	}
	renewal := f.complete(t, 1, 1)
	price := payment.NativeMoney{Currency: "USD", MinorUnits: "4000"}
	zero := payment.NativeMoney{Currency: "USD", MinorUnits: "0"}
	renewal.Completion.Offer, renewal.Completion.Total = plans.max.Offer, price
	renewal.Completion.Lines[0].Amount = price
	renewal.Completion.Lines[0].Breakdown = &payment.NativeLineBreakdown{Subtotal: price, Discount: zero, Tax: zero}
	renewal.Completion.Lines[0].Period = &payment.NativePaidInterval{StartsAt: ends.Format(time.RFC3339Nano), EndsAt: ends.AddDate(0, 1, 0).Format(time.RFC3339Nano)}
	if receipt := f.receive(t, renewal); receipt.Disposition != "applied" {
		t.Fatalf("renewal after the upgrades: disposition %q", receipt.Disposition)
	}
	if grant := f.grantFrom(t, ends); grant.limit != "60.00000000" || grant.plan != plans.max.PlanID || grant.offer != "monthly-max" {
		t.Fatalf("renewed grant %+v", grant)
	}
	var amount string
	if err := f.db.QueryRowContext(f.ctx, `SELECT (o.amount*100)::bigint::text FROM gettok_native_paid_cycles c JOIN payment_orders o ON o.id=c.order_id
WHERE c.purchase_id=$1 AND c.starts_at=$2`, f.purchase.ID, ends).Scan(&amount); err != nil || amount != "4000" {
		t.Fatalf("renewal order amount %q %v", amount, err)
	}
}

// TestNativePaymentsPlanChangeProrationCreditNeedsAGrantedUpgrade delivers Paddle's
// proration credit after the upgrade charge. Only the bounded credit for the old
// plan of a granted, not withdrawn upgrade passes, and the bound grows with the tax
// paid on the period. A credit above the old price times the rate, taxed or not, a
// credit on the upgrade's own transaction, which paid for no replaced plan, and a
// credit after the upgrade was refunded each hold the transaction and restrict the
// grant it funded.
func TestNativePaymentsPlanChangeProrationCreditNeedsAGrantedUpgrade(t *testing.T) {
	cases := map[string]struct {
		tax      string // Tax minor units the period paid on the 1000 price.
		refunded bool   // Whether the upgrade charge is refunded before the credit.
		own      bool   // Whether the credit names the upgrade's own transaction.
		amount   string // Credited minor units including tax.
		held     bool   // Whether the credit is held as adverse evidence.
		limit    string // Monthly limit after the credit.
	}{
		"taxed old price":       {"200", false, false, "600", false, "20.00000000"},
		"above the taxed bound": {"200", false, false, "602", true, "20.00000000"},
		"above the old price":   {"0", false, false, "502", true, "20.00000000"},
		"on the upgrade itself": {"0", false, true, "500", true, "10.00000000"},
		"refunded upgrade":      {"0", true, false, "500", true, "10.00000000"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f, plans := newNativePlanChangeFixture(t)
			f.openPlanChanges(t)
			now := time.Now().UTC().Truncate(time.Microsecond)
			ends := now.Add(15 * 24 * time.Hour)
			if receipt := f.receive(t, f.periodFact(t, 1, ends, c.tax)); receipt.Disposition != "applied" {
				t.Fatalf("period disposition %q", receipt.Disposition)
			}
			starts := ends.AddDate(0, -1, 0)
			f.requestUpgrade(t, f.planService(t, plans, newPlanHost(plans), true), "monthly-std", "granted-upgrade-request")
			if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
				t.Fatalf("upgrade disposition %q", receipt.Disposition)
			}
			// The first adverse receipt names the hold; a refund before the credit keeps its own.
			hold := ""
			if c.refunded {
				refund := f.upgradeFact(t, 5, 2, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
				refund.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
				f.receiveHeld(t, refund, "adverse_evidence")
				hold = "payments:" + refund.MessageID
			}
			credited := f.periodFact(t, 2, ends, c.tax)
			if c.own {
				credited = f.upgradeFact(t, 5, 2, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
			}
			credited.Adjustments = []json.RawMessage{prorationCredit(credited.Aggregate.ID, c.amount)}
			if !c.held {
				if receipt := f.receive(t, credited); receipt.Disposition != "applied" {
					t.Fatalf("bounded credit disposition %q", receipt.Disposition)
				}
			} else {
				f.receiveHeld(t, credited, "adverse_evidence")
				if hold == "" {
					hold = "payments:" + credited.MessageID
				}
			}
			if grant := f.grantFrom(t, starts); grant.hold != hold || grant.limit != c.limit {
				t.Fatalf("grant after the credit %+v, want hold %q", grant, hold)
			}
		})
	}
}

// receiptReason reads the stored reason of a delivered message.
func (f *nativeFinancialFixture) receiptReason(t *testing.T, message *payment.NativeEvidenceEnvelope) string {
	t.Helper()
	var reason string
	if err := f.db.QueryRowContext(f.ctx, `SELECT reason FROM gettok_native_payment_receipts WHERE producer_namespace=$1 AND message_id=$2`,
		f.producer, message.MessageID).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	return reason
}

// TestNativePaymentsPlanChangeEarlyProrationCreditWaitsForItsUpgrade delivers
// Paddle's proration credit on the period's transaction before the upgrade charge.
// While the accepted upgrade request may still be charged, the credit is held
// without restricting the grant, and the periodic sweep leaves it alone. The
// charge's receipt replays it and the granted upgrade explains it. If 72 hours pass
// from the credit's first receipt with no charge and no other receipt of the
// purchase, the sweep replays it, holds it as adverse and restricts the grant like
// any other adjustment, although the request itself is still recent, even when
// older waiting receipts fail to replay on every sweep and fill its first batch.
// Turning plan changes off keeps that deadline: the store without them leaves the
// wait alone in its ordinary replays and its sweep still ends it.
func TestNativePaymentsPlanChangeEarlyProrationCreditWaitsForItsUpgrade(t *testing.T) {
	for _, ending := range []string{"charge arrives", "window ends", "switched off"} {
		t.Run(ending, func(t *testing.T) {
			f, plans := newNativePlanChangeFixture(t)
			f.openPlanChanges(t)
			now := time.Now().UTC().Truncate(time.Microsecond)
			ends := now.Add(15 * 24 * time.Hour)
			f.activateUntil(t, ends)
			starts := ends.AddDate(0, -1, 0)
			f.requestUpgrade(t, f.planService(t, plans, newPlanHost(plans), true), "monthly-std", "early-credit-request")
			credited := f.periodFact(t, 2, ends, "0")
			credited.Adjustments = []json.RawMessage{prorationCredit(credited.Aggregate.ID, "500")}
			f.receiveHeld(t, credited, "plan_change_credit_awaiting_upgrade")
			if grant := f.grantFrom(t, starts); grant.limit != "10.00000000" || grant.hold != "" {
				t.Fatalf("a waiting credit restricted the grant %+v", grant)
			}
			sweeper := f.store
			if ending == "switched off" {
				off, err := NewNativeStore(f.db, f.scope, f.producer)
				if err != nil {
					t.Fatal(err)
				}
				if err := off.ReplayHeld(f.ctx, f.purchase.RequestKey, 32); err != nil || f.receiptReason(t, credited) != "plan_change_credit_awaiting_upgrade" {
					t.Fatalf("an ordinary replay without plan changes ended the wait early: %v", err)
				}
				sweeper = off
			}
			if replayed, err := sweeper.ExpireCreditWaits(f.ctx, 32); err != nil || replayed != 0 || f.receiptReason(t, credited) != "plan_change_credit_awaiting_upgrade" {
				t.Fatalf("the sweep replayed a credit inside its window: %d %v", replayed, err)
			}
			if ending != "charge arrives" {
				if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_payment_receipts SET created_at=created_at-interval '73 hours' WHERE producer_namespace=$1 AND message_id=$2`,
					f.producer, credited.MessageID); err != nil {
					t.Fatal(err)
				}
				if ending == "window ends" {
					// Two older waiting receipts whose bytes no longer decode, touched before the
					// credit, fail on every sweep. The first sweep of two tries both and reports
					// them; each failure moves its receipt behind the credit, so the next sweep of
					// one reaches the credit instead of starving it.
					if _, err := f.db.ExecContext(f.ctx, `INSERT INTO gettok_native_payment_receipts(producer_namespace,message_id,body_digest,body,purchase_key,
financial_scope,aggregate_type,aggregate_id,revision,disposition,reason,created_at,updated_at)
SELECT producer_namespace,'broken-'||n||'-'||message_id,body_digest,'{}'::bytea,purchase_key,financial_scope,aggregate_type,aggregate_id||'-broken-'||n,revision,disposition,reason,
created_at-interval '1 hour',updated_at-n*interval '1 hour' FROM gettok_native_payment_receipts,generate_series(1,2) n WHERE producer_namespace=$1 AND message_id=$2`,
						f.producer, credited.MessageID); err != nil {
						t.Fatal(err)
					}
					if replayed, err := sweeper.ExpireCreditWaits(f.ctx, 2); replayed != 0 || err == nil || f.receiptReason(t, credited) != "plan_change_credit_awaiting_upgrade" {
						t.Fatalf("first sweep over the broken receipts replayed %d: %v", replayed, err)
					}
				}
				limit := 32
				if ending == "window ends" {
					limit = 1
				}
				if replayed, err := sweeper.ExpireCreditWaits(f.ctx, limit); replayed != 1 || err != nil {
					t.Fatalf("sweep after the window replayed %d: %v", replayed, err)
				}
				if reason := f.receiptReason(t, credited); reason != "adverse_evidence" {
					t.Fatalf("credit after the window: %q", reason)
				}
				if grant := f.grantFrom(t, starts); grant.limit != "10.00000000" || grant.hold != "payments:"+credited.MessageID {
					t.Fatalf("grant after the window %+v", grant)
				}
				return
			}
			if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
				t.Fatalf("upgrade disposition %q", receipt.Disposition)
			}
			if got := f.disposition(t, credited); got != "applied" {
				t.Fatalf("credit replayed after the upgrade: %s", got)
			}
			if grant := f.grantFrom(t, starts); grant.limit != "20.00000000" || grant.plan != plans.std.PlanID || grant.hold != "" {
				t.Fatalf("grant after the upgrade and its credit %+v", grant)
			}
		})
	}
}

// TestNativePaymentsPlanChangeRefundWithdrawsUnusedExtra refunds an upgrade after
// part of its extra was spent. The grant loses only the extra still above usage,
// rounded up to eight decimals, and is held for review; a repeated refund takes
// nothing more. Usage itself is never rewritten.
func TestNativePaymentsPlanChangeRefundWithdrawsUnusedExtra(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	f.activateUntil(t, ends)
	starts := ends.AddDate(0, -1, 0)
	service := f.planService(t, plans, newPlanHost(plans), true)
	f.requestUpgrade(t, service, "monthly-std", "refunded-upgrade-request")
	if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
		t.Fatalf("upgrade disposition %q", receipt.Disposition)
	}
	if _, err := f.db.ExecContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=14.123456781 WHERE user_id=$1 AND starts_at=$2`, f.purchase.UserID, starts); err != nil {
		t.Fatal(err)
	}
	refund := f.upgradeFact(t, 5, 2, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
	refund.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
	f.receiveHeld(t, refund, "adverse_evidence")
	// limit 20 and usage 14.123456781: the unused part is 20 - 14.12345679.
	grant := f.grantFrom(t, starts)
	if grant.limit != "14.12345679" || grant.hold != "payments:"+refund.MessageID || grant.plan != plans.std.PlanID {
		t.Fatalf("grant after the refund %+v", grant)
	}
	again := f.upgradeFact(t, 5, 3, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
	again.Adjustments = refund.Adjustments
	f.receiveHeld(t, again, "adverse_evidence")
	var withdrawn, usage string
	if err := f.db.QueryRowContext(f.ctx, `SELECT c.withdrawn_usd::text,g.monthly_usage_usd::text FROM gettok_native_plan_changes c JOIN user_subscriptions g ON g.id=c.grant_id
WHERE c.purchase_id=$1`, f.purchase.ID).Scan(&withdrawn, &usage); err != nil {
		t.Fatal(err)
	}
	if limit := f.grantFrom(t, starts).limit; limit != "14.12345679" || withdrawn != "5.87654321" || usage != "14.1234567810" {
		t.Fatalf("repeated refund left limit %s, withdrawn %s, usage %s", limit, withdrawn, usage)
	}
}

// TestNativePaymentsPlanChangeHoldsWhatItCannotGrant keeps the grant unchanged for
// every upgrade charge it cannot match: with the switch off, for a target nobody
// requested, for amounts that are not the plan prices times the rate and for a
// proration that does not end with the current paid period. Each keeps its own
// reason, and the request stays available for the charge that does match.
func TestNativePaymentsPlanChangeHoldsWhatItCannotGrant(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	f.activateUntil(t, ends)
	starts := ends.AddDate(0, -1, 0)
	service := f.planService(t, plans, newPlanHost(plans), true)
	f.requestUpgrade(t, service, "monthly-std", "held-upgrade-request")
	f.receiveHeld(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends), "paid_profile_mismatch")
	f.openPlanChanges(t)
	f.receiveHeld(t, f.upgradeFact(t, 6, 1, f.purchase.Catalog, plans.max, "0.5", "2000", "-500", now, ends), "plan_change_unrecorded")
	f.receiveHeld(t, f.upgradeFact(t, 7, 1, f.purchase.Catalog, plans.std, "0.5", "1500", "-500", now, ends), "plan_change_amount_mismatch")
	f.receiveHeld(t, f.upgradeFact(t, 8, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends.Add(time.Hour)), "plan_change_period_mismatch")
	if grant := f.grantFrom(t, starts); grant.limit != "10.00000000" || grant.plan != f.purchase.Catalog.PlanID || grant.hold != "" {
		t.Fatalf("held upgrade charges changed the grant %+v", grant)
	}
	if all, _ := f.planChanges(t, "500"); all != 0 {
		t.Fatalf("held upgrade charges stored %d plan change rows", all)
	}
	if receipt := f.receive(t, f.upgradeFact(t, 9, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
		t.Fatalf("matching upgrade disposition %q", receipt.Disposition)
	}
	if grant := f.grantFrom(t, starts); grant.limit != "20.00000000" {
		t.Fatalf("matching upgrade left the grant %+v", grant)
	}
}

// TestNativePaymentsPlanChangeCreditWaitIsBounded keeps the payer from stretching
// the wait of an early proration credit. A request the host left pending counts and
// the credit waits, but its retries reach the host at most
// NativePlanChangeDispatchLimit times, and their fresh answers do not extend the
// window: once the request was stored more than 72 hours ago, a retry no longer
// calls the host and the credit's replay holds it as adverse. A request whose
// response was lost is not known to have reached Paddle, so its credit is adverse
// at once, and a retry after the subscription's cancel was scheduled does not call
// the host either. A downgrade the host left pending brings no credit, so it opens
// no wait; for a purchase made before the catalog ranked its plans, whose snapshots
// carry no rank, a pending request counts as an upgrade only when its target is
// dearer than the plan paid for now. Only a credit on the transaction that paid the
// plan paid for now can belong to an upgrade still to be charged: after a granted
// upgrade, a credit on that upgrade's charge waits for the next one, while a credit
// on the period's transaction, which paid the replaced plan, holds at once even
// below the price of the plan paid for now.
func TestNativePaymentsPlanChangeCreditWaitIsBounded(t *testing.T) {
	setup := func(t *testing.T) (*nativeFinancialFixture, *nativePlanChangeHostFixture, *payment.NativeRecurring, time.Time) {
		t.Helper()
		f, plans := newNativePlanChangeFixture(t)
		f.openPlanChanges(t)
		ends := time.Now().UTC().Truncate(time.Microsecond).Add(15 * 24 * time.Hour)
		f.activateUntil(t, ends)
		host := newPlanHost(plans)
		return f, host, f.planService(t, plans, host, true), ends
	}
	credit := func(t *testing.T, f *nativeFinancialFixture, ends time.Time) *payment.NativeEvidenceEnvelope {
		t.Helper()
		credited := f.periodFact(t, 2, ends, "0")
		credited.Adjustments = []json.RawMessage{prorationCredit(credited.Aggregate.ID, "500")}
		return credited
	}
	t.Run("retries do not extend it", func(t *testing.T) {
		f, host, service, ends := setup(t)
		pending := payment.NativePlanChange{State: "pending"}
		host.answers["monthly-std"] = pending
		key := payment.NativeManagementKey(f.purchase.UserID, "bounded-upgrade-01")
		for range payment.NativePlanChangeDispatchLimit + 2 {
			f.changePlan(t, service, "monthly-std", "bounded-upgrade-01", pending)
		}
		if host.calls[key] != payment.NativePlanChangeDispatchLimit {
			t.Fatalf("host calls %d, want %d", host.calls[key], payment.NativePlanChangeDispatchLimit)
		}
		credited := credit(t, f, ends)
		f.receiveHeld(t, credited, "plan_change_credit_awaiting_upgrade")
		// Stored 73 hours ago; the retries above just refreshed updated_at.
		if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_management_requests SET created_at=created_at-interval '73 hours',dispatches=0
WHERE purchase_id=$1`, f.purchase.ID); err != nil {
			t.Fatal(err)
		}
		f.changePlan(t, service, "monthly-std", "bounded-upgrade-01", pending)
		if host.calls[key] != payment.NativePlanChangeDispatchLimit {
			t.Fatalf("a request older than its window reached the host: %d calls", host.calls[key])
		}
		if err := f.store.ReplayHeld(f.ctx, f.purchase.RequestKey, 32); err != nil {
			t.Fatal(err)
		}
		if reason := f.receiptReason(t, credited); reason != "adverse_evidence" {
			t.Fatalf("credit of an expired request: %q", reason)
		}
		if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.hold != "payments:"+credited.MessageID {
			t.Fatalf("grant after the expired wait %+v", grant)
		}
	})
	t.Run("pending downgrade does not count", func(t *testing.T) {
		f, host, service, ends := setup(t)
		pending := payment.NativePlanChange{State: "pending"}
		host.answers["monthly-basic"] = pending
		f.changePlan(t, service, "monthly-basic", "pending-downgrade-01", pending)
		credited := credit(t, f, ends)
		f.receiveHeld(t, credited, "adverse_evidence")
		if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.hold != "payments:"+credited.MessageID {
			t.Fatalf("grant after a credit beside a pending downgrade %+v", grant)
		}
	})
	t.Run("only the plan paid for now waits", func(t *testing.T) {
		f, host, service, ends := setup(t)
		plans := host.plans
		now := time.Now().UTC().Truncate(time.Microsecond)
		f.requestUpgrade(t, service, "monthly-std", "replaced-upgrade-01")
		if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
			t.Fatalf("first upgrade disposition %q", receipt.Disposition)
		}
		f.requestUpgrade(t, service, "monthly-max", "replaced-upgrade-02")
		// The first upgrade's charge paid Standard, 2000, the plan paid for now.
		current := f.upgradeFact(t, 5, 2, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
		current.Adjustments = []json.RawMessage{prorationCredit(current.Aggregate.ID, "1000")}
		f.receiveHeld(t, current, "plan_change_credit_awaiting_upgrade")
		// The period's transaction paid Lite, 1000: 900 is above what the granted upgrade
		// explains, and the next upgrade starts from Standard, so it is not waited for.
		replaced := credit(t, f, ends)
		replaced.Adjustments = []json.RawMessage{prorationCredit(replaced.Aggregate.ID, "900")}
		f.receiveHeld(t, replaced, "adverse_evidence")
		if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.hold != "payments:"+replaced.MessageID || grant.limit != "20.00000000" {
			t.Fatalf("grant after a credit on the replaced plan %+v", grant)
		}
	})
	t.Run("lost response does not count", func(t *testing.T) {
		f, host, service, ends := setup(t)
		host.failures["monthly-std"] = 1
		unknown := payment.NativePlanChange{State: "unknown"}
		f.changePlan(t, service, "monthly-std", "lost-upgrade-0001", unknown)
		credited := credit(t, f, ends)
		f.receiveHeld(t, credited, "adverse_evidence")
		if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET state='cancel_scheduled' WHERE id=$1`, f.purchase.ID); err != nil {
			t.Fatal(err)
		}
		f.changePlan(t, service, "monthly-std", "lost-upgrade-0001", unknown)
		if calls := host.calls[payment.NativeManagementKey(f.purchase.UserID, "lost-upgrade-0001")]; calls != 1 {
			t.Fatalf("a canceled purchase retried its request: %d calls", calls)
		}
	})
	t.Run("unranked plan compares prices", func(t *testing.T) {
		// Lite costs 1000: Standard at 2000 is an upgrade and waits, Basic at 500 is not.
		for target, want := range map[string]string{"monthly-std": "plan_change_credit_awaiting_upgrade", "monthly-basic": "adverse_evidence"} {
			t.Run(target, func(t *testing.T) {
				f, plans := newNativePlanChangeFixture(t)
				if _, err := f.db.ExecContext(f.ctx, `UPDATE gettok_native_purchases SET offer=offer-'planRank' WHERE id=$1`, f.purchase.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := f.db.ExecContext(f.ctx, `UPDATE payment_orders SET plan_snapshot=plan_snapshot#-'{offer,planRank}' WHERE id=$1`, f.purchase.OrderID); err != nil {
					t.Fatal(err)
				}
				// The catalog still ranks Lite, so the request is accepted as before.
				f.purchase.Catalog.Offer.PlanRank = nil
				f.openPlanChanges(t)
				ends := time.Now().UTC().Truncate(time.Microsecond).Add(15 * 24 * time.Hour)
				f.activateUntil(t, ends)
				host := newPlanHost(plans)
				pending := payment.NativePlanChange{State: "pending"}
				host.answers[target] = pending
				f.changePlan(t, f.planService(t, plans, host, true), target, "unranked-"+target, pending)
				f.receiveHeld(t, credit(t, f, ends), want)
			})
		}
	})
}

// TestNativePaymentsPlanChangeHoldsMisplacedCharges holds an upgrade charge for a
// period that already renewed at the old plan, which would contradict that renewal,
// and keeps one provider transaction from paying both a cycle and an upgrade charge,
// in either order. A transaction found paying both is held as paid_cycle_conflict
// and restricts the grant it funded first.
func TestNativePaymentsPlanChangeHoldsMisplacedCharges(t *testing.T) {
	setup := func(t *testing.T) (*nativeFinancialFixture, nativePlanCatalog, time.Time, time.Time) {
		t.Helper()
		f, plans := newNativePlanChangeFixture(t)
		f.openPlanChanges(t)
		now := time.Now().UTC().Truncate(time.Microsecond)
		ends := now.Add(15 * 24 * time.Hour)
		f.activateUntil(t, ends)
		f.requestUpgrade(t, f.planService(t, plans, newPlanHost(plans), true), "monthly-std", "misplaced-upgrade-01")
		return f, plans, now, ends
	}
	t.Run("after the next period", func(t *testing.T) {
		f, plans, now, ends := setup(t)
		if receipt := f.receive(t, f.renewalAt(t, 1, 1, plans.lite, ends)); receipt.Disposition != "applied" {
			t.Fatalf("renewal at the old plan %+v", receipt)
		}
		f.receiveHeld(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends), "plan_change_period_mismatch")
		for _, starts := range []time.Time{ends.AddDate(0, -1, 0), ends} {
			if grant := f.grantFrom(t, starts); grant.limit != "10.00000000" || grant.plan != plans.lite.PlanID || grant.hold != "" {
				t.Fatalf("grant from %s after a late upgrade charge %+v", starts, grant)
			}
		}
	})
	t.Run("upgrade charge on the period's transaction", func(t *testing.T) {
		f, plans, now, ends := setup(t)
		reused := f.upgradeFact(t, 0, 2, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
		f.receiveHeld(t, reused, "paid_cycle_conflict")
		if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.limit != "10.00000000" || grant.plan != plans.lite.PlanID || grant.hold != "payments:"+reused.MessageID {
			t.Fatalf("grant after a reused transaction %+v", grant)
		}
		if all, _ := f.planChanges(t, "500"); all != 0 {
			t.Fatalf("a reused transaction stored %d plan change rows", all)
		}
	})
	t.Run("renewal on the upgrade's transaction", func(t *testing.T) {
		f, plans, now, ends := setup(t)
		if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
			t.Fatalf("upgrade disposition %q", receipt.Disposition)
		}
		reused := f.renewalAt(t, 5, 2, plans.std, ends)
		f.receiveHeld(t, reused, "paid_cycle_conflict")
		if grant := f.grantFrom(t, ends.AddDate(0, -1, 0)); grant.limit != "10.00000000" || grant.hold != "payments:"+reused.MessageID {
			t.Fatalf("grant after a reused transaction %+v", grant)
		}
		if renewed := f.count(t, `SELECT count(*) FROM gettok_native_paid_cycles c JOIN gettok_native_purchases p ON p.id=c.purchase_id WHERE p.user_id=$1`); renewed != 1 {
			t.Fatalf("a reused transaction paid %d cycles", renewed)
		}
	})
}

// TestNativePaymentsPlanChangeRacesAdmissionAndRedelivery delivers three revisions of
// one upgrade charge while three clients keep admitting and settling 0.75 USD
// requests on the exhausted grant. Every delivery is applied and the extra is added
// once. Each admission sees the old limit and is refused as exhausted, or the new
// one and is accepted while the accepted-work capacity of one is free; nothing fails
// with a lock error. Once the payer has spent until the amended limit refuses, the
// settled work covers exactly the extra: the covered total never exceeds the old
// limit plus the extra, and the operator covers the rest of the last request.
func TestNativePaymentsPlanChangeRacesAdmissionAndRedelivery(t *testing.T) {
	f, plans := newNativePlanChangeFixture(t)
	f.openPlanChanges(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ends := now.Add(15 * 24 * time.Hour)
	f.activateUntil(t, ends)
	starts := ends.AddDate(0, -1, 0)
	service := f.planService(t, plans, newPlanHost(plans), true)
	f.requestUpgrade(t, service, "monthly-std", "raced-upgrade-request")
	var grant int64
	if err := f.db.QueryRowContext(f.ctx, `UPDATE user_subscriptions SET monthly_usage_usd=10 WHERE user_id=$1 AND starts_at=$2 RETURNING id`, f.purchase.UserID, starts).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	group := f.purchase.Catalog.Terms.GroupIDs[0]
	identity := "native-plan-change-" + strconv.FormatInt(f.purchase.UserID, 10)
	secret, epoch := "sk-gtkn-"+identity, "synthetic-authority-epoch-0000000002"
	var key int64
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO api_keys(user_id,key,name,group_id,billing_mode,preferred_subscription_id,managed_by) VALUES($1,$2,$3,$4,'subscription',$5,'gtkn:abcdefghijklmnopqrstuvwxyza') RETURNING id`, f.purchase.UserID, secret, identity, group, grant).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `INSERT INTO gettok_native_grants(id,user_id,installation_id,client_id,resource,authority_epoch,security_version,expires_at) VALUES($1,$2,$1,'agent-teams-desktop','http://127.0.0.1:19000',$3,1,NOW()+interval '30 days')`, identity, f.purchase.UserID, epoch); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(f.ctx, `INSERT INTO gettok_native_recipients(grant_id,binding_id,operation_id,payload_hash,user_id,key_id,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,state) VALUES($1,'recipient','operation','digest',$2,$3,$4,$5,$6,'gpt-5.1','opencode','http://127.0.0.1:19000/v1','active')`, identity, f.purchase.UserID, key, secret, grant, group); err != nil {
		t.Fatal(err)
	}
	settlement := billingpostgres.NewSettlementStore(f.db, timezone.NewCalendar(time.UTC), nil)
	if prepared, err := settlement.PrepareNativeGrant(f.ctx, f.purchase.UserID, key, group, epoch, secret); err != nil || prepared.ID != grant {
		t.Fatalf("funding handoff %+v %v", prepared, err)
	}
	// spend admits one request and settles it at 0.75 USD, below the plan's 1 USD
	// request bound, through the production settlement; a refused admission spends nothing.
	spend := func() error {
		native, err := settlement.AdmitNativeUsage(f.ctx, billing.NativeAdmissionRequest{
			UserID: f.purchase.UserID, KeyID: key, KeyCredential: secret, GrantID: grant, GroupID: group,
			Model: "gpt-5.1", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: epoch,
			CurrentAccountVersion: func(string, string) int64 { return 1 },
		})
		if err != nil {
			return err
		}
		_, err = settlement.Apply(f.ctx, &billing.UsageBillingCommand{
			RequestID: native.AdmissionID, APIKeyID: key, UserID: f.purchase.UserID, ActorUserID: f.purchase.UserID,
			APIKeyBillingMode: billing.APIKeyBillingModeSubscription, PreferredSubscriptionID: &grant, GroupID: &group, Model: "gpt-5.1",
			BillableAmountUSD: 0.75, BaseAmountUSD: 0.75, NativeUsage: native,
		})
		return err
	}
	if err := spend(); !errors.Is(err, billing.ErrMonthlyLimitExceeded) {
		t.Fatalf("admission on the exhausted grant: %v", err)
	}
	start := make(chan struct{})
	var wait sync.WaitGroup
	results := make(chan error, 6)
	for revision := int64(1); revision <= 3; revision++ {
		raw, digest := evidenceBytes(t, f.upgradeFact(t, 5, revision, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends))
		wait.Add(2)
		go func() {
			defer wait.Done()
			<-start
			receipt, err := f.store.Receive(f.ctx, raw, digest, f.purchase.RequestKey)
			if err == nil && receipt.Disposition != "applied" {
				err = errors.New("upgrade delivery disposition " + receipt.Disposition)
			}
			results <- err
		}()
		go func() {
			defer wait.Done()
			<-start
			for range 8 {
				if err := spend(); err != nil && !errors.Is(err, billing.ErrMonthlyLimitExceeded) && !errors.Is(err, billing.ErrNativeAdmissionInvalid) {
					results <- err
					return
				}
			}
			results <- nil
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	// The payer spends what the race left until the amended limit refuses.
	for spent := 0; ; spent++ {
		err := spend()
		if errors.Is(err, billing.ErrMonthlyLimitExceeded) {
			break
		}
		if err != nil || spent == 40 {
			t.Fatalf("spending after the upgrade: %v", err)
		}
	}
	var limit, usage, covered, operator string
	var settled, open int
	var balanced bool
	// trim_scale keeps the comparison independent of each column's declared scale.
	if err := f.db.QueryRowContext(f.ctx, `SELECT trim_scale(g.monthly_limit_usd)::text,trim_scale(g.monthly_usage_usd)::text,
trim_scale(COALESCE(sum(a.customer_covered_usd),0))::text,trim_scale(COALESCE(sum(a.operator_covered_usd),0))::text,
count(a.id) FILTER (WHERE a.state='settled'),count(a.id) FILTER (WHERE a.state<>'settled'),
COALESCE(sum(a.actual_cost_usd)=sum(a.customer_covered_usd)+sum(a.operator_covered_usd),false)
FROM user_subscriptions g LEFT JOIN gettok_native_admissions a ON a.grant_id=g.id WHERE g.id=$1 GROUP BY g.id`, grant).
		Scan(&limit, &usage, &covered, &operator, &settled, &open, &balanced); err != nil {
		t.Fatal(err)
	}
	// 13 requests of 0.75 cover 9.75; the 14th covers the last 0.25 and leaves 0.5 to the operator.
	if limit != "20" || usage != "20" || covered != "10" || operator != "0.5" || settled != 14 || open != 0 || !balanced {
		t.Fatalf("raced upgrade left limit %s, usage %s, covered %s, operator %s, %d settled, %d open, balanced %v",
			limit, usage, covered, operator, settled, open, balanced)
	}
	if all, _ := f.planChanges(t, "500"); all != 1 {
		t.Fatalf("raced deliveries stored %d plan change rows", all)
	}
}

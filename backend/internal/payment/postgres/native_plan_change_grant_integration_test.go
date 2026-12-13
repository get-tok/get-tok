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
// recorded total minor units for the transaction that paid them.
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
// cycle stay. The collected total becomes one completed order, and a repeated or
// revised delivery of the same charge changes nothing.
func TestNativePaymentsPlanChangeUpgradeAmendsTheCurrentGrant(t *testing.T) {
	vectors := map[string]struct {
		remaining            time.Duration // Time left in the paid period.
		rate, charge, credit string        // Paddle's rate and the proration lines.
		limit, total         string        // Expected monthly limit and collected total.
	}{
		"start":  {27 * 24 * time.Hour, "0.9", "1800", "-900", "28.00000000", "900"},
		"middle": {15 * 24 * time.Hour, "0.5", "1000", "-500", "20.00000000", "500"},
		"late":   {31 * time.Minute, "0.000694444444444444", "1", "", "10.01388888", "1"},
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
			upgrade := f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, v.rate, v.charge, v.credit, now, ends)
			if receipt := f.receive(t, upgrade); receipt.Disposition != "applied" {
				t.Fatalf("upgrade disposition %q", receipt.Disposition)
			}
			after := f.grantFrom(t, starts)
			if after.limit != v.limit || after.daily != "15.00000000" || after.plan != plans.std.PlanID || after.offer != "monthly-std" ||
				after.hold != "" || after.cycle != before.cycle || after.ends != before.ends {
				t.Fatalf("amended grant %+v from %+v", after, before)
			}
			if all, paid := f.planChanges(t, v.total); all != 1 || paid != 1 {
				t.Fatalf("%d plan change rows, %d with the collected order", all, paid)
			}
			current, err := service.Current(f.ctx, f.purchase.UserID)
			if err != nil || current.PaidPlan().Offer.OfferID != "monthly-std" || current.PlanChange == nil || current.PlanChange.State != "succeeded" {
				t.Fatalf("current purchase after the upgrade %+v %v", current, err)
			}
			if receipt := f.receive(t, upgrade); receipt.Disposition != "applied" {
				t.Fatalf("repeated delivery disposition %q", receipt.Disposition)
			}
			revised := f.upgradeFact(t, 5, 2, f.purchase.Catalog, plans.std, v.rate, v.charge, v.credit, now, ends)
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

// TestNativePaymentsPlanChangeProrationCreditNeedsAGrantedUpgrade keeps a proration
// credit adverse unless it is the bounded credit for the old plan of a granted
// upgrade. A credit while the upgrade is only requested, a credit above the old price
// times the rate, and a credit on the upgrade's own transaction, which paid for no
// replaced plan, each hold the transaction and restrict the grant it funded.
func TestNativePaymentsPlanChangeProrationCreditNeedsAGrantedUpgrade(t *testing.T) {
	cases := map[string]struct {
		key     string // Request key of the upgrade.
		granted bool   // Whether the upgrade charge is granted before the credit.
		own     bool   // Whether the credit names the upgrade's own transaction.
		amount  string // Credited minor units including tax.
		limit   string // Monthly limit after the hold.
	}{
		"requested only":        {"credit-before-grant", false, false, "500", "10.00000000"},
		"above the old price":   {"credit-above-bound", true, false, "502", "20.00000000"},
		"on the upgrade itself": {"credit-on-upgrade-1", true, true, "500", "10.00000000"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f, plans := newNativePlanChangeFixture(t)
			f.openPlanChanges(t)
			now := time.Now().UTC().Truncate(time.Microsecond)
			ends := now.Add(15 * 24 * time.Hour)
			initial := f.activateUntil(t, ends)
			starts := ends.AddDate(0, -1, 0)
			f.requestUpgrade(t, f.planService(t, plans, newPlanHost(plans), true), "monthly-std", c.key)
			if c.granted {
				if receipt := f.receive(t, f.upgradeFact(t, 5, 1, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)); receipt.Disposition != "applied" {
					t.Fatalf("upgrade disposition %q", receipt.Disposition)
				}
			}
			credited := f.complete(t, 0, 2)
			credited.Completion.Lines[0].Period = initial.Completion.Lines[0].Period
			if c.own {
				credited = f.upgradeFact(t, 5, 2, f.purchase.Catalog, plans.std, "0.5", "1000", "-500", now, ends)
			}
			credited.Adjustments = []json.RawMessage{prorationCredit(credited.Aggregate.ID, c.amount)}
			f.receiveHeld(t, credited, "adverse_evidence")
			if grant := f.grantFrom(t, starts); grant.hold != "payments:"+credited.MessageID || grant.limit != c.limit {
				t.Fatalf("grant after an unmatched credit %+v", grant)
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

// TestNativePaymentsPlanChangeRacesAdmissionAndRedelivery delivers three revisions of
// one upgrade charge while three admissions run on the exhausted grant. Every
// delivery is applied, the extra is added once, and each admission either sees the
// old limit and is refused as exhausted, or the new one and is accepted until the
// accepted-work capacity of one is used; nothing fails with a lock error.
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
	admit := func() error {
		_, err := settlement.AdmitNativeUsage(f.ctx, billing.NativeAdmissionRequest{
			UserID: f.purchase.UserID, KeyID: key, KeyCredential: secret, GrantID: grant, GroupID: group,
			Model: "gpt-5.1", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: epoch,
			CurrentAccountVersion: func(string, string) int64 { return 1 },
		})
		return err
	}
	if err := admit(); !errors.Is(err, billing.ErrMonthlyLimitExceeded) {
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
			if err := admit(); err != nil && !errors.Is(err, billing.ErrMonthlyLimitExceeded) && !errors.Is(err, billing.ErrNativeAdmissionInvalid) {
				results <- err
				return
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
	// After the race the new limit admits one request unless a raced admission already took the only slot.
	if err := admit(); err != nil && !errors.Is(err, billing.ErrNativeAdmissionInvalid) {
		t.Fatalf("admission after the upgrade: %v", err)
	}
	var accepted int
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM gettok_native_admissions WHERE grant_id=$1 AND state='accepted'`, grant).Scan(&accepted); err != nil {
		t.Fatal(err)
	}
	if got := f.grantFrom(t, starts); got.limit != "20.00000000" || accepted != 1 {
		t.Fatalf("raced upgrade left limit %s and %d accepted admissions", got.limit, accepted)
	}
	if all, _ := f.planChanges(t, "500"); all != 1 {
		t.Fatalf("raced deliveries stored %d plan change rows", all)
	}
}

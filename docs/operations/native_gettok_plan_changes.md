# Native plan changes

This document describes how a native subscriber moves between plans in the
middle of a paid period. GetTok records plan change requests behind its own
switch, `native_payments.plan_changes`, which is off by default. With it off, a
payer with a live purchase or an unexpired paid period cannot change or buy
another plan, and the cabinet shows Upgrade and Downgrade as unavailable.

| Part | State |
| --- | --- |
| Payments SDK 0.8.0 | `changePlan` with `prorated_now` and `next_renewal`, `plan_change` completions, plan ranks |
| Payment host | `/v1/subscriptions/change-plan`; billing chosen from catalog `planRank` ([host README](../../integrations/payments-host/README.md#private-rest-boundary)) |
| Catalogs | Optional `planRank`, identical in both ([catalog rules](native_gettok_subscriptions.md)) |
| GetTok requests | `POST /api/v1/subscriptions/native/change-plan` stores the request and calls the route while `plan_changes` is on (migration 337) |
| GetTok grants | Upgrades: a matching `plan_change` charge amends the current grant while `plan_changes` is on. Downgrades: not yet, a renewal at the lower price is held |

## Switch and browser routes

`native_payments.plan_changes: true` opens plan changes for the monthly offers
of the main scope, but only while `checkout_enabled` is also true, because an
upgrade charges the payer at once. The payment host needs its own
`planChanges: true`. The manual one-time scope never takes the switch; GetTok
refuses to start when a scope with it on sells a non-monthly offer.

With the switch off, `POST /change-plan` answers like closed checkout (503),
`GET /offers` reports `planChanges: false`, nothing calls the host, and
`plan_change` evidence stays held as before (`paid_profile_mismatch`). The
evidence side grants on the switch alone, so closing checkout does not hold an
upgrade the host already charged. Turning the switch off while an upgrade is
in flight holds its charge; turning it on again does not replay a held receipt.

| Route | Fields |
| --- | --- |
| `GET /offers` | `planChanges`, and `planRank` on every ranked offer |
| `GET /current` | `currentOfferId` and `currentPlanName` (the plan paid for now); `pendingOfferId`, `pendingPlanName`, `pendingEffectiveAt` for a scheduled downgrade; `planChange` (`requestKey`, `offerId`, `state`, optional `billing`) for the latest request; `planChangeBlocked`: `renewal_too_close`, `past_due`, `downgrade_pending` or null |
| `POST /change-plan` | Body `{offerId, requestKey}`; returns `state` (`succeeded`, `pending`, `rejected`, `unknown`), `billing` when succeeded and `reason` when rejected: `renewal_too_close`, `past_due`, `downgrade_pending`, `same_plan`, `catalog_mismatch`, `conflict` or `unavailable` |

The browser picks only the target and a request key; the host chooses the
billing from the plan ranks. GetTok checks a new key before it stores
anything: the purchase is active, its paid period ends more than 30 minutes
from now, the target is a ranked monthly catalog offer other than the plan
paid for now, and no upgrade is asked while a downgrade is pending. Asking for
the paid plan while a downgrade is pending cancels the downgrade. A refused
request stores nothing. An accepted one is stored with the target's catalog
snapshot before the host call. A repeated key returns its stored outcome
without calling the host again, unless the outcome is `pending` or `unknown`:
then the same key is sent again and the host replays the original operation. The
same key with another target is `conflict`. A confirmed `next_renewal` request
sets the pending plan, or clears it when it cancels the downgrade.

| Change | When it applies | Money | Allowance |
| --- | --- | --- | --- |
| Upgrade | Immediately, except in the last 30 minutes before renewal and while payment is past due | Prorated difference charged now; billing date unchanged | Current grant raised by the prorated allowance difference |
| Downgrade | Requested any time Paddle accepts a change; takes effect at the next renewal | Nothing now; next renewal at the lower price | Current grant unchanged; next grant uses the lower plan |
| Cancel a scheduled downgrade | Before the renewal, with the same Paddle limits | Nothing | Nothing |

Paddle refuses item changes in those two cases: "You can't make changes to a
subscription if the next billing period is within 30 minutes, or the
subscription status is `past_due`." Cancellation is a separate operation and
is not covered by this design. The cabinet keeps Upgrade and Downgrade disabled
then and says why; a past-due payer first updates the payment method.

One-paid-period purchases (the manual `one_time` profile) have no renewal to
change. In the last seven days of a period their buyers can pay for the next
one-paid-period offer in advance, and the cabinet offers it on those rows of the
plan table; any other plan is chosen after the period ends.

## Decisions

The owner has not chosen these yet. Each row is the usual SaaS choice and is
the default until the owner overrides it.

| Question | Default | Reason |
| --- | --- | --- |
| How Paddle bills an upgrade | `PATCH /subscriptions/{id}` replaces the single item with the new price, `proration_billing_mode: prorated_immediately`, `on_payment_failure: prevent_change` | Paddle: "Prorated amount is calculated now. The customer is billed the prorated amount now." With `prevent_change`, "In case of payment failure, prevent the change to the subscription from applying." |
| What the buyer sees before paying | Paddle preview (`PATCH /subscriptions/{id}/preview`) amount, shown in the confirm dialog | The charge is computed by Paddle, not by GetTok |
| Billing date | Unchanged | Keeps one renewal date and one paid period per month |
| Extra allowance on upgrade | `(newAllowance - oldAllowance) * rate`, where `rate` is the proration rate Paddle reports on the upgrade transaction | The buyer gets allowance in the same proportion as the money paid; nothing is granted twice and nothing already paid is lost |
| Already used allowance | Kept on the same grant | Spend before the upgrade still counts against the period |
| Daily and weekly limits, models, request limits | Switch to the new plan at the upgrade | The buyer paid for the new plan for the rest of the period |
| Downgrade timing | At the next renewal | The current period is already paid; no refunds or credits to track |
| How Paddle schedules a downgrade | When the buyer asks, `PATCH /subscriptions/{id}` replaces the item with the lower price and `proration_billing_mode: do_not_bill`; GetTok records the pending downgrade and leaves the current grant alone | Paddle has no future-dated item change: `scheduled_change` only cancels, pauses or resumes, and "When updating, you may only set to `null`". With `do_not_bill`, "Paddle does not bill for the subscription changes", so the next renewal bills the lower price. Paddle shows the lower plan from the request on, while GetTok keeps the paid plan until the period ends |
| Where the scheduled downgrade lives | When Paddle confirms the item change, the SDK subscription binding records it in `planChanges`; `binding.offer` stays on the paid plan until a period that starts after the change is observed. The GetTok purchase keeps its paid offer and gets a `pending_offer`; the renewal at the lower price completes against that pending offer and creates the lower-plan grant | The current grant stays on the plan that was paid for, and a renewal at the new price is expected, not held |
| Cancel a scheduled downgrade | The same `PATCH` back to the current price with `do_not_bill`; the pending offer is cleared when Paddle confirms | Nothing is billed either way |
| Upgrade while a downgrade is scheduled | Refused until the scheduled downgrade is canceled | Paddle already holds the lower price, so proration would start from a price the buyer did not pay for this period |
| Refund or chargeback of an upgrade transaction | The unused added allowance is removed (the limit never drops below usage rounded up to eight decimals) and the grant is held for review; a partial refund removes the whole unused extra | Same rule as other adverse evidence on a paid transaction |
| Paddle's proration credit for the unused old plan | An approved credit of the transaction itself, with only `proration` allocations, is not adverse when that transaction paid the old plan of a granted, not withdrawn upgrade (the period's paid cycle, or an earlier upgrade of the same grant) and the credited total is at most the old price times the rate, scaled by the tax paid on the period, plus one minor unit. Any other adjustment still holds, including a credit that arrives before its upgrade is granted | Paddle books that credit on the transaction that paid for the old plan; it is not a refund, but GetTok only accepts it when it can tie it to an upgrade it granted |
| Taxes | Prices keep tax mode `location` | The paid check compares the plan price before tax, so the upgrade check needs the prorated amount before tax as well. Assumption to confirm in the sandbox: Paddle taxes the prorated charge by the buyer's location like any other transaction; the proration page does not mention tax |

Sources: Paddle [proration](https://developer.paddle.com/concepts/subscriptions/proration)
("Paddle's subscription billing engine calculates proration to the minute"),
[upgrade or downgrade](https://developer.paddle.com/build/subscriptions/replace-products-prices-upgrade-downgrade)
and [update a subscription](https://developer.paddle.com/api-reference/subscriptions/update-subscription).

### Example

Lite costs USD 6 and Standard USD 16. Suppose their catalog allowances are
`A_lite` and `A_std`. A Lite buyer upgrades exactly halfway through the period.

1. Paddle charges `(16 - 6) * 0.5 = USD 5` now and reports `rate = 0.5`.
2. The current grant limit becomes `A_lite + (A_std - A_lite) * 0.5`.
3. Usage stays where it was. If Lite was already exhausted, the buyer can
   spend `(A_std - A_lite) * 0.5` more before the renewal.
4. The renewal charges USD 16 and creates a normal Standard grant.

## Why the current grant is amended in place

A second grant for the rest of the period looks simpler but breaks under load.
Work admitted before the upgrade settles against its original grant. If the
remaining allowance moved to a new grant, that work could be covered by both.

Amending the same grant row avoids this. The amendment takes the payer lock
that admission and settlement already take, then locks the grant row. An
admission sees either the old limit or the new one, never a mix, and every
settlement keeps writing to the same counter.

The database guard that keeps paid grants immutable allows only this amendment:
the limits may grow and the paid terms may switch to the target offer, and only
when a plan-change row for the same grant and provider transaction is written in
the same database transaction. This follows the transaction-local marker the
early renewal already uses to shorten a grant.

## Idempotency and failure cases

| Case | Result |
| --- | --- |
| Same plan-change request repeated | The retained request key returns the original operation; Paddle is not called twice |
| Same upgrade transaction delivered twice | Unique `(financial_scope, transaction_ref)` returns the retained amendment; the limit grows once |
| Payment fails | `prevent_change` leaves the Paddle subscription unchanged; no transaction completes, GetTok changes nothing |
| Upgrade transaction arrives after the next period was granted, or its proration does not end with the current paid period | Held as `plan_change_period_mismatch` for an operator |
| Upgrade charge with no matching request: another target, a refused or `next_renewal` request, or a request that already funded a charge | Held as `plan_change_unrecorded` |
| Proration lines of the transaction are not the catalog prices times Paddle's rate | Held as `plan_change_amount_mismatch`. There is no preview yet, so each line is compared with its plan price times the rate, within one minor unit on its subtotal before tax or on its amount; no discount is allowed and the total must be their positive sum |
| Change requested in the last 30 minutes or while past due | Refused before Paddle is called; the cabinet shows why |
| Two upgrades in one period | Each transaction adds its own prorated difference from the plan it started on |
| Refund or chargeback of the upgrade | Unused added allowance removed once, grant held |
| Downgrade `PATCH` accepted by Paddle but its result lost | The retained request key reads the Paddle subscription again; a lower item price there records the pending offer, otherwise the request is retried |
| Renewal at a price GetTok has no pending offer for, for example after a change in the Paddle dashboard | Held as `plan_change_unrecorded_price` for an operator; the current grant still ends at its period end |
| Cancel of a scheduled downgrade after the old price was archived in Paddle | Refused; the downgrade stays and the cabinet says so |
| Refund or chargeback of a renewal after a downgrade | Same rule as any other renewal: that period's grant is withdrawn down to its usage and the purchase is held |

## Work needed

| Owner | Work |
| --- | --- |
| Payments SDK | Done in 0.8.0 except the preview: no `PATCH /subscriptions/{id}/preview` command yet, so a confirm dialog can only show an estimate from GetTok's own prices |
| Payment host | Done: `/v1/subscriptions/change-plan`. A preview route waits for the SDK preview |
| GetTok | Done: migration 337 (plan change table, pending plan columns, the `change_plan` management kind, the guard exceptions), the browser routes and the upgrade amendment under payer and purchase locks, with renewals at the upgraded plan. Open: the switch to the pending plan at renewal; Upgrade action in the cabinet |
| Desktop | Nothing beyond the [exhausted allowance refusal](native_gettok_subscriptions.md#native_allowance_refusal) |

The SDK turns a matching `subscription_update` transaction into a `plan_change`
completion. With `plan_changes` on, GetTok grants it as described above; with
it off, the completion stays held. The cabinet keeps Upgrade and Downgrade
unavailable until the downgrade renewal ships.

Work admitted before an upgrade settles against the amended grant, so it is
priced with the target plan's terms. Settlement never charges more than the
admission's maximum cost, and a withdrawn extra only moves the uncovered part
of in-flight work to the operator.

## Tests that must exist before enabling it

1. Allowance math for upgrades at the start, middle and last allowed minute of
   a period (31 minutes before renewal), and for two upgrades in one period;
   refusal inside the last 30 minutes and while past due. Done:
   `TestNativePaymentsPlanChangeUpgradeAmendsTheCurrentGrant`,
   `TestNativePaymentsPlanChangeSecondUpgradeAndRenewal`,
   `TestNativePaymentsPlanChangeRefusals`.
2. A concurrent admission and an amendment on the same payer: total covered
   spend never exceeds `oldLimit + extra`. Done:
   `TestNativePaymentsPlanChangeRacesAdmissionAndRedelivery`.
3. A duplicated upgrade delivery changes the limit once. Done in the tests of 1
   and 2.
4. Refund of the upgrade after part of the extra allowance is spent. Done:
   `TestNativePaymentsPlanChangeRefundWithdrawsUnusedExtra`.
5. A scheduled downgrade followed by renewal creates the lower-plan grant, and
   a canceled one renews at the current plan. Open.
6. The full synthetic journey: buy Lite, exhaust it, get the 402 refusal, upgrade
   from the cabinet, and send a request that succeeds. Open.

Plan changes stay disabled in production until the Paddle sandbox has run the
real upgrade and renewal.

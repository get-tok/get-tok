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
| GetTok grants | While `plan_changes` is on. Upgrades: a matching `plan_change` charge amends the current grant. Downgrades: a lifecycle observation that confirms the change schedules the pending plan, and the renewal at its price grants it |
| Cabinet | Upgrade, Downgrade and Keep actions on the plan table while `GET /offers` reports `planChanges: true` |
| Production | Off. The Paddle sandbox has not run a real upgrade, downgrade and renewal yet |

## Switch and browser routes

`native_payments.plan_changes: true` opens plan changes for the monthly offers
of the main scope, but only while `checkout_enabled` is also true, because an
upgrade charges the payer at once. The payment host needs its own
`planChanges: true`. The manual one-time scope never takes the switch; GetTok
refuses to start when a scope with it on sells a non-monthly offer.

With the switch off, `POST /change-plan` answers like closed checkout (503),
`GET /offers` reports `planChanges: false`, nothing calls the host,
`plan_change` evidence and renewals at any price other than the plan paid for
now stay held as before (`paid_profile_mismatch`), and lifecycle observations
schedule nothing. The evidence side follows the switch alone, so closing
checkout does not hold a change the host already made. Turning the switch off
while a change is in flight holds its charge or its renewal; turning it on again
does not replay a receipt held while it was off.

| Route | Fields |
| --- | --- |
| `GET /offers` | `planChanges`, and `planRank` on every ranked offer |
| `GET /current` | `currentOfferId` and `currentPlanName` (the plan paid for now); `pendingOfferId`, `pendingPlanName`, `pendingEffectiveAt` for a confirmed scheduled downgrade; `planChange` (`requestKey`, `offerId`, `state`, optional `billing`) for the latest request; `planChangeBlocked`: `renewal_too_close`, `past_due`, `unavailable` (the purchase is no longer active, for example its cancel is scheduled, or has no paid period), `change_pending`, `downgrade_pending` or null |
| `POST /change-plan` | Body `{offerId, requestKey}`; returns `state` (`succeeded`, `pending`, `rejected`, `unknown`), `billing` when succeeded and `reason` when rejected: `renewal_too_close`, `past_due`, `change_pending`, `downgrade_pending`, `same_plan`, `catalog_mismatch`, `conflict` or `unavailable` |

The browser picks only the target and a request key; the host chooses the
billing from the plan ranks. GetTok checks a new key before it stores
anything: the purchase is active, its paid period ends more than 30 minutes
from now, no earlier change waits for its confirmation (`change_pending`,
below), the target is a ranked monthly catalog offer other than the plan paid
for now, and no upgrade is asked while a downgrade is pending. Asking for the
paid plan while a downgrade is pending cancels the downgrade. A refused request
stores nothing. An accepted one is stored with the target's catalog snapshot
before the host call. A repeated key returns its stored outcome without calling
the host again, unless the outcome is `pending` or `unknown`: then the same key
is sent again and the host replays the original operation. For such a retry an
`unsupported` answer (the host's or Paddle's plan changes were switched off in
between) or the SDK's `rejected` `unavailable` says nothing about the operation
the first call may have dispatched, so the request stays `unknown` and its
charge can still be granted; for a new key both are a final `unavailable`.
Each host call is counted on the request before it goes out: one request
reaches the host at most eight times, the first call included, and only within
72 hours of being stored, and a known key is not sent again once the purchase
can no longer change plans (`unavailable`: its cancel is scheduled, it is held,
or it has no paid period). In each of those cases the answer is the stored
outcome without a host call. Counting changes neither the request's state nor
its last answer. The same key with another target is `conflict`. The answer is always the outcome stored for the
key, so it matches `planChange.state` in `GET /current`. The host's answer
never changes a grant or the pending plan; only payment evidence does.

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

## Confirmation and `change_pending`

A request is confirmed by payment evidence, not by the host's answer: an upgrade
when its `plan_change` charge is granted, a downgrade or its cancel when a
lifecycle observation shows Paddle holding the new price (below). Confirmation
sets `confirmed_at` on the request, together with the `succeeded` state when the
host's answer was lost.

While a request that was not refused has no `confirmed_at`, every new request
key is refused with `change_pending`, and `GET /current` reports it. Until then
the plan paid for now and the pending plan still look unchanged, so a second
change would start from a plan Paddle no longer holds and its evidence could
not match. The block covers `unknown` and `pending` requests too; the cabinet
retries those under their own key, which the block never refuses.

The block ends 72 hours after the request's last answer even without a
confirmation, so a confirmation that never arrives cannot block changes for
good. The bound comes from Paddle's delivery: with
`on_payment_failure: prevent_change` Paddle collects the prorated charge while
it applies the upgrade and applies nothing when that payment fails, and a
`do_not_bill` item change applies at once, so both notifications exist when the
host answers. Paddle retries a live notification "up to 60 attempts in total
over about two days"
([respond to webhooks](https://developer.paddle.com/webhooks/respond-to-webhooks));
the third day covers the payment host's own delivery. After the bound the payer
may ask again, and the SDK refuses a change from a price Paddle no longer holds.

<a id="native_plan_change_renewal"></a>
## Downgrades and the renewal

A downgrade, and the change back to the plan paid for now that cancels one,
only replaces the Paddle price with `do_not_bill`. The host's `succeeded` says
Paddle accepted the request; it does not prove which price Paddle holds
afterwards, so GetTok schedules nothing from it.

The SDK publishes the subscription binding with every lifecycle observation. Its
`planChanges` lists the changes made through the SDK, and an entry gets its
`confirmedVersion` once the SDK observes the subscription at that change's
target price. Only the latest change can be confirmed, so the price Paddle
holds is the target of the last confirmed entry. With `plan_changes` on, each
newer lifecycle observation reads that entry:

| Last confirmed entry | Effect on the purchase |
| --- | --- |
| None, or an upgrade (`prorated_now`) | Nothing; an upgrade is granted by its charge |
| `next_renewal` to the plan paid for now | Cancel: the pending plan is cleared and the request that asked for it is confirmed |
| `next_renewal` to another plan that a stored request targets | The pending plan becomes that request's target snapshot, effective at the entry's period end; the request is confirmed |
| `next_renewal` to a plan no stored request targets | Nothing; a renewal at that price stays held as `plan_change_unrecorded_price` |
| On another stream, with an unknown billing or an unreadable period end | Nothing is scheduled and the observation is held as `subscription_plan_change_invalid` for an operator. Its status, cancellation and version still apply: every later observation repeats the entry, so holding all of it would keep a past due or canceled subscription looking active. Both effects fail closed: a past due or canceled status takes effect and stops further plan changes, and since no downgrade was scheduled or cancelled, a renewal at the price the entry confirms is held (`plan_change_unconfirmed`, or `plan_change_pending_mismatch` for a cancelled downgrade) instead of granted until an operator resolves it |

The entry counts only when its period ends where the current paid period ends.
A change of a period that already renewed has done its work, so repeating its
entry in later observations changes nothing. The lifecycle check accepts a
binding offer that is the purchased plan, the plan paid for now, the pending
plan or a target of a request that was not refused, because the SDK moves the
binding to a downgrade's target once it sees the next period, possibly before
GetTok grants it.

A renewal of a monthly purchase is checked against one plan:

| Renewal | Result |
| --- | --- |
| Pending plan's offer, starting exactly at `pending_effective_at` | Granted with the pending plan's allowance, limits, terms and plan ID; in the same transaction the pending plan becomes the plan paid for now and the pending columns clear |
| Plan paid for now, starting at or after `pending_effective_at` | Held as `plan_change_pending_mismatch`: Paddle was confirmed to hold the lower price |
| Plan paid for now, before `pending_effective_at` or with nothing pending | Granted as before |
| Pending plan's offer, starting before `pending_effective_at` | Held as `plan_change_period_mismatch` for an operator: no later evidence moves that boundary, so it is not replayed |
| Another offer that a stored request targets, or the pending plan's offer starting after `pending_effective_at` | Held as `plan_change_unconfirmed`: its upgrade charge, its lifecycle confirmation or the renewal at the boundary has not been applied yet |
| Any other offer | Held as `plan_change_unrecorded_price` for an operator |

A later revision of a transaction that already paid a cycle is checked against
the plan that cycle's order kept. Paddle delivers the renewal, the lifecycle
observation and an upgrade charge as separate notifications in no guaranteed
order. Receipts held as `plan_change_unconfirmed`,
`plan_change_pending_mismatch`, `plan_change_awaiting_source` and
`plan_change_credit_awaiting_upgrade` (below) are therefore replayed, like `awaiting_initial_cycle`, after the next applied or observed
receipt of the same purchase, and while `plan_changes` is on only; a waiting
credit also has its own deadline worker (below). A renewal at
the lower price that arrives before the confirmation is granted when the
confirmation arrives; a renewal at the old price after a confirmed cancel is
granted once the cancel's observation clears the pending plan. Each replay checks
the receipt again from the start, so it grants nothing the original delivery
could not. Apart from the credit, these replays have no deadline: a receipt whose
evidence never comes stays held and is replayed again after each receipt of the
purchase. Each receipt replays at most 32 of them, oldest first, and a failed one
does not stop the rest, but more than 32 that never resolve on one purchase delay
newer ones until an operator settles the old ones. Each needs a Paddle anomaly,
such as a change made in the dashboard or a lost notification, so this is not
expected in practice.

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
| How Paddle schedules a downgrade | When the buyer asks, `PATCH /subscriptions/{id}` replaces the item with the lower price and `proration_billing_mode: do_not_bill`; GetTok leaves the current grant alone and records the pending downgrade once a lifecycle observation confirms it | Paddle has no future-dated item change: `scheduled_change` only cancels, pauses or resumes, and "When updating, you may only set to `null`". With `do_not_bill`, "Paddle does not bill for the subscription changes", so the next renewal bills the lower price. Paddle shows the lower plan from the request on, while GetTok keeps the paid plan until the period ends |
| Where the scheduled downgrade lives | When Paddle confirms the item change, the SDK subscription binding records it in `planChanges`; `binding.offer` stays on the paid plan until a period that starts after the change is observed. The GetTok purchase keeps its paid plan and gets `pending_catalog` (the request's target snapshot), `pending_effective_at` (the paid period end) and `pending_request_key`; the renewal at the lower price grants that snapshot and makes it the plan paid for now | The current grant stays on the plan that was paid for, and a renewal at the new price is expected, not held |
| Cancel a scheduled downgrade | The same `PATCH` back to the current price with `do_not_bill`; the pending plan is cleared when a lifecycle observation confirms it | Nothing is billed either way |
| Upgrade while a downgrade is scheduled | Refused until the scheduled downgrade is canceled | Paddle already holds the lower price, so proration would start from a price the buyer did not pay for this period |
| Refund or chargeback of an upgrade transaction | The unused added allowance is removed (the limit never drops below usage rounded up to eight decimals) and the grant is held for review; a partial refund removes the whole unused extra | Same rule as other adverse evidence on a paid transaction |
| Paddle's proration credit for the unused old plan | An approved credit of the transaction itself, with only `proration` allocations, is not adverse when that transaction paid the old plan of a granted, not withdrawn upgrade (the period's paid cycle, or an earlier upgrade of the same grant) and the credited total is at most the old price times the rate, scaled by the tax paid on the period, plus one minor unit. A credit that arrives before its upgrade charge waits as `plan_change_credit_awaiting_upgrade` (below) without restricting the grant. Any other adjustment still holds | Paddle books that credit on the transaction that paid for the old plan; it is not a refund, but GetTok only accepts it when it can tie it to an upgrade it granted |
| Taxes | Prices keep tax mode `location` | The paid check compares the plan price before tax, so the upgrade check needs the prorated amount before tax as well. The completed order of an upgrade records the charge less the credit, each on the side that matched its price, so tax added on top is left out just as a cycle order records the plan price. Assumption to confirm in the sandbox: Paddle taxes the prorated charge by the buyer's location like any other transaction; the proration page does not mention tax |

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

<a id="native_plan_change_credit"></a>
### A proration credit before its upgrade charge

Paddle books the credit for the unused old plan on the transaction that paid
for it and the upgrade charge on a new transaction, so the SDK may deliver the
credit first. Until the upgrade is granted no row ties the credit to it, and
holding it as adverse would restrict the grant for good: a held adverse
transaction never clears, even after the charge arrives.

With `plan_changes` on, such a credit is held as
`plan_change_credit_awaiting_upgrade` and restricts nothing while all of these
hold:

- the receipt names the purchase's request key, carries no flags and nothing
  but approved credits of its own transaction with only `proration`
  allocations;
- that transaction paid the plan paid for now in the current, unexpired period
  that no later period follows: the period's paid cycle while its plan is still
  the plan paid for now, or the granted, not withdrawn upgrade to that plan. Only
  that plan can be the source of an upgrade still to be charged, so a credit on
  the transaction of a plan an earlier upgrade replaced never waits;
- the credit is at most that plan's full price, scaled by the tax paid on the
  period, plus one minor unit;
- the purchase has a `change_plan` request that the host accepted as an
  immediate upgrade (`succeeded` with `prorated_now`) or still reports
  `pending` for an upgrade (a target ranked above the plan paid for now or,
  when either has no rank, dearer), that has funded no charge yet and was
  created less than 72 hours ago. A pending downgrade never brings a credit,
  and a request whose host response was lost (`unknown`) is not known to have
  reached Paddle; neither counts;
- the credit's first receipt, the earliest receipt of the transaction held for
  it, is less than 72 hours old.

Both deadlines are fixed: the request's `created_at`, which a retry never
changes, and the credit's first receipt. A payer who retries the request cannot
extend the wait, and the retries themselves are bounded (below).

The upgrade charge's receipt replays the held credit, and the granted upgrade
then checks it against the usual bound (the old price times the rate). Once a
deadline has passed, a replay holds the credit as `adverse_evidence` and
restricts the grant like any other adjustment. Besides the next applied or
observed receipt of the purchase, a worker that runs every five minutes replays
every credit first received more than 72 hours ago, so the hold comes at most a
few minutes after the deadline even when no other receipt arrives. Each run
replays at most 32, least recently tried first. A replay that fails does not stop
the others and counts as tried now, so the next run tries it after the rest:
receipts that keep failing cannot fill every run and keep newer credits from their
deadline. The worker runs whenever native payments are on, with `plan_changes` on
or off: turning the switch off keeps the deadline of a credit that was already
waiting, and the replay then holds it without waiting further. With the switch off
the ordinary replays leave such a credit alone until that deadline, its upgrade
charge is held as `paid_profile_mismatch` and no longer releases it, and a new
credit no granted upgrade explains is adverse at once. A rollback therefore turns
the host's `planChanges` off first and keeps `plan_changes` on until no credit
waits ([upgrade notes](upgrade_notes.md)). A later revision of a
credit that a granted upgrade already released waits again only for another
request that has funded nothing, inside that request's own 72 hours. The cost of waiting: a credit that belongs to no upgrade leaves the
grant usable for at most those 72 hours. Paddle books such a credit only for an
item change it applied; with `prevent_change` an upgrade whose charge fails
applies nothing, so a credit without its charge needs a change made outside
GetTok, for example in the Paddle dashboard, which an operator sees anyway.

A retryable error (503) was not used: the SDK retries a delivery eight times
over about an hour (30 seconds doubling up to an hour) and then quarantines it,
which is shorter than the window Paddle needs to deliver the charge.

Assumption to confirm in the sandbox: the shape of Paddle's credit for an
upgrade, which transaction it names, whether it arrives as an adjustment of the
old transaction with only `proration` allocations, and the order in which the
two notifications arrive.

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
the same database transaction, and while the grant still has the row's source
plan and offer, so the amendment applies once. Withdrawing the extra after a
refund records the amount and the limit it leaves on the row first; the guard
then admits lowering the limit by exactly that amount to exactly that limit,
once. This follows the transaction-local marker the early renewal already uses
to shorten a grant. The row also keeps the SDK's `operationId` of the charge,
for reconciliation with the payment host.

A repeated delivery of an applied upgrade charge checks, as for a paid cycle,
that its plan change row, the grant it names and its completed order still
exist, so a restore that lost them is held as `native_restore_gap`. It does not
check the amendment itself: later upgrades and refunds change the same limit and
plan, so no stored value proves it. The row, the order and the amendment commit
in one database transaction, so only restoring tables separately could split
them; restore the native tables together.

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
| Downgrade `PATCH` accepted by Paddle but its result lost | The request stays `unknown` and new keys get `change_pending`. A retry under the same key makes the host replay the original operation, so Paddle is not called twice. A lifecycle observation that confirms the change first marks the request `succeeded`, and the retry returns that without calling the host |
| Second change while the first is not confirmed | Refused with `change_pending` for up to 72 hours after the first request's last answer |
| Renewal at the lower price before the confirming lifecycle observation, or at the target of an upgrade whose charge has not been granted | Held as `plan_change_unconfirmed`; replayed and granted after that confirmation or charge |
| Renewal at the plan paid for now while a confirmed downgrade is pending | Held as `plan_change_pending_mismatch`; replayed after the next observation, and granted if that observation confirms a cancel |
| Second upgrade charge that arrives before the first upgrade's charge | Held as `plan_change_awaiting_source` when its source plan is the target of an earlier upgrade whose charge is not granted; replayed and granted after that charge |
| Proration credit that arrives before its upgrade charge | Held as `plan_change_credit_awaiting_upgrade` without restricting the grant; replayed after the charge and then applied, or held as `adverse_evidence` within minutes once 72 hours have passed since the request was stored or since the credit's first receipt ([above](#native_plan_change_credit)) |
| Proration credit while the only upgrade request lost its host response | Adverse at once: the request is not known to have reached Paddle |
| Payer retries a `pending` or `unknown` request again and again | At most eight host calls per request, none after 72 hours or once the purchase is `unavailable`; the retries never extend a credit's wait |
| Proration credit after the upgrade was refunded | Adverse: a withdrawn upgrade explains no credit; the grant keeps the refund's hold |
| Upgrade charge on a transaction that paid a cycle, or a cycle on a transaction that paid an upgrade charge | Held as `paid_cycle_conflict`; the grant the transaction funded first is held |
| Retry of an `unknown` request answered `unsupported` or `unavailable` | Stays `unknown`; its charge is still granted, and the next retry returns `succeeded` without calling the host |
| Change requested after a cancel was scheduled | Refused with `unavailable`; `GET /current` reports the same block |
| Renewal at a price no request names, for example after a change in the Paddle dashboard | Held as `plan_change_unrecorded_price` for an operator; the current grant still ends at its period end |
| Lifecycle observation whose last confirmed change is on another stream or unreadable | Held as `subscription_plan_change_invalid`; nothing is scheduled, but its status still applies |
| Renewal at the pending plan that starts before `pending_effective_at` | Held as `plan_change_period_mismatch` for an operator |
| Two changes sent at the same moment under different keys, for example from two tabs | Both can pass the `change_pending` check, which reads the purchase without a lock, and both reach the host. Each request funds at most one charge, a charge from the other's target waits as `plan_change_awaiting_source`, and a charge no request explains stays held, so nothing is granted twice; at worst an operator looks at a held charge. The cabinet sends one change at a time |
| A `pending` or `unknown` request after the host stopped receiving its retries | Once `change_pending` ends, the cabinet stops offering its retry and lets the payer start a new change; the request's charge is still granted if it arrives |
| Cancel of a scheduled downgrade after the old price was archived in Paddle | Refused; the downgrade stays and the cabinet says so |
| Refund or chargeback of a renewal after a downgrade | Same rule as any other renewal ("Old-period refund or dispute" in the [subscription operations](native_gettok_subscriptions.md)): the grant that renewal funded gets the refund hold and keeps its usage; the lower plan stays the plan paid for now |

## Work needed

| Owner | Work |
| --- | --- |
| Payments SDK | Done in 0.8.0 except the preview: no `PATCH /subscriptions/{id}/preview` command yet, so a confirm dialog can only show an estimate from GetTok's own prices |
| Payment host | Done: `/v1/subscriptions/change-plan`. A preview route waits for the SDK preview |
| GetTok | Done: migration 337 (plan change table, pending plan columns, request confirmation, the `change_plan` management kind, the guard exceptions), the browser routes, the upgrade amendment under payer and purchase locks, downgrades scheduled from lifecycle confirmation, the switch to the pending plan at renewal, `change_pending`, replayed holds for out-of-order delivery, and the cabinet actions. Open: the sandbox run and the synthetic journey (test 6) |
| Desktop | Nothing beyond the [exhausted allowance refusal](native_gettok_subscriptions.md#native_allowance_refusal) |

The SDK turns a matching `subscription_update` transaction into a `plan_change`
completion. With `plan_changes` on, GetTok grants it as described above; with
it off, the completion stays held. The cabinet offers Upgrade, Downgrade and
Keep only while `GET /offers` reports `planChanges: true`, and shows the
`planChangeBlocked` reason otherwise.

A purchase saved before its offer had a `planRank` keeps that snapshot, while a
change back to it targets the ranked catalog entry. For such a purchase, a
confirmed cancel of a downgrade schedules the ranked entry of the same plan
instead of clearing the pending plan. The renewal then bills and grants that
entry, so no money is lost, but until that renewal the cabinet shows the same
plan as scheduled and upgrades wait.

Work admitted before an upgrade settles against the amended grant, so it is
priced with the target plan's terms. Settlement never charges more than the
admission's maximum cost, and a withdrawn extra only moves the uncovered part
of in-flight work to the operator.

## Tests that must exist before enabling it

1. Allowance math for upgrades at the start, middle and last allowed minute of
   a period (31 minutes before renewal), and for two upgrades in one period;
   refusal inside the last 30 minutes, while past due and after a cancel was
   scheduled. Done:
   `TestNativePaymentsPlanChangeUpgradeAmendsTheCurrentGrant`,
   `TestNativePaymentsPlanChangeSecondUpgradeAndRenewal`,
   `TestNativePaymentsPlanChangeRefusals`.
2. Concurrent admissions with settlement and an amendment on the same payer:
   total covered spend never exceeds `oldLimit + extra`. Done:
   `TestNativePaymentsPlanChangeRacesAdmissionAndRedelivery` settles 0.75 USD
   requests through the production settlement while three deliveries of the
   charge race them, spends until the amended limit refuses, and checks that
   usage ends exactly at the new limit, the customer covered exactly the extra
   and the operator covered the rest of the last request.
3. A duplicated upgrade delivery changes the limit once. Done in the tests of 1
   and 2.
4. Refund of the upgrade after part of the extra allowance is spent. Done:
   `TestNativePaymentsPlanChangeRefundWithdrawsUnusedExtra`. The guard admits
   each amendment and withdrawal once: `TestNativePaymentsPlanChangeGuard`.
   Proration credits: `TestNativePaymentsPlanChangeProrationCreditNeedsAGrantedUpgrade`
   (taxed bound, credit on the upgrade itself, after a refund),
   `TestNativePaymentsPlanChangeEarlyProrationCreditWaitsForItsUpgrade` (the
   charge releases the wait; the sweep holds it after 72 hours, also with
   `plan_changes` turned off) and
   `TestNativePaymentsPlanChangeCreditWaitIsBounded` (retries neither extend the
   wait nor exceed eight host calls; a lost response and a pending downgrade do
   not count; only a credit on the transaction that paid the plan paid for now
   waits). A
   charge after the next period and a transaction paying both a cycle and a
   charge: `TestNativePaymentsPlanChangeHoldsMisplacedCharges`. A retried
   request answered `unsupported`:
   `TestNativePaymentsPlanChangeKeepsADispatchedRequestOpen`.
5. A scheduled downgrade followed by renewal creates the lower-plan grant, and
   a canceled one renews at the current plan. Done:
   `TestNativePaymentsPlanChangeDowngradeRenewsAtTheLowerPlan` (also an
   unconfirmed downgrade and a refund of the lower-plan renewal),
   `TestNativePaymentsPlanChangeCanceledDowngradeRenewsAtTheCurrentPlan`.
   Related: `TestNativePaymentsPlanChangeLostDowngradeReply`,
   `TestNativePaymentsPlanChangeRenewalWaitsForItsUpgrade`,
   `TestNativePaymentsPlanChangeBlocksAndReordersUpgrades`,
   `TestNativePaymentsPlanChangeEqualAllowanceUpgrade`,
   `TestNativePaymentsPlanChangeInvalidConfirmationKeepsTheStatus` and
   `TestNativePaymentsPlanChangeOffKeepsRenewals`.
6. The full synthetic journey: buy Lite, exhaust it, get the 402 refusal, upgrade
   from the cabinet, and send a request that succeeds. Open.

Plan changes stay disabled in production until the Paddle sandbox has run a
real upgrade, a downgrade with its renewal and a canceled downgrade. That run
must also show the lifecycle observation that confirms a renewal-time change.
GetTok schedules a downgrade only from that observation. It must also show
Paddle's proration credit for the upgrade: the transaction it names, its
allocations and whether it can arrive before the upgrade charge
([above](#native_plan_change_credit)).

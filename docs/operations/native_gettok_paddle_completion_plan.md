# Paddle completion plan for native GetTok subscriptions

Status: in progress, updated 12 December 2026 with real sandbox results and review fixes. Baselines: GetTok `5bc50e618e274da63540fa6d56bf1cdb672984ad`,
Desktop `feat/provider-migration-stage-1` at `bc1554bc7e5fbe3dc6eb6ea5c5d5a9d15ce793fc`,
pinned Payments SDK `c69b004d5822c34c4ce11966333745eeddb24b45`. On 13 December 2026 the
payments host moved to the released Payments SDK 0.7.0 (`b6eb7318fe`) and then to 0.8.0
(`9b0c4bb2bf`), which adds plan changes; see the update note in
section 3. The rest of this plan records the 12 December state.

This plan covers the three Paddle items that are still open after the merchant 47300
sandbox evaluation. NOWPayments and the Desktop binding-restore defect are tracked
separately and are out of scope here.

| Item | Current state | Blocking reason |
| --- | --- | --- |
| 1. Actual monthly renewal | Real early renewal and real declined renewal observed on an isolated stand that ran the first drafts of #26 and #27; both are merged since, and their later review fixes are covered by tests only; natural month-end renewal not observed | Paddle sandbox has no clock control; the shortest real renewal is a billing date 30 minutes ahead |
| 2. Desktop journey on merchant terms | NOT QUALIFIED; offer version 2 merged in #23, capped at the 16,384 `gpt-4o-mini` output limit | Desktop OpenCode requests exceed the version 1 limits on every call, and its 32,000 output cap also exceeds version 2 |
| 3. Production checkout and SDK acceptance | Live merchant profile prepared and closed ([live merchant](native_gettok_paddle_live.md)); SDK pin was an unreleased candidate until the 0.7.0 pin on 13 December | SDK release pinned since 13 December; tax mode decided (`location`); owner inputs for plan bindings, checkout destination and live credentials |

## 1. Actual monthly renewal

### Current state

- Native paid cycles keep exact provider bounds. A new cycle that overlaps an
  existing native grant for the payer is held with `overlapping_paid_period`
  ([native_evidence.go](../../backend/internal/payment/postgres/native_evidence.go), `applyEvidence`),
  except an early renewal of the same purchase and subscription since #26.
- Paddle sandbox has no test clock. The webhook simulator sends events without a
  transaction. The dashboard and API can change `next_billed_at`
  ([Paddle: change billing dates](https://developer.paddle.com/build/subscriptions/change-billing-dates)),
  but moving the date earlier shortens the paid period that native custody already
  granted with the original end.
- Observed on 11 December 2026 in the sandbox dashboard (read only): four GetTok
  subscriptions are active with scheduled cancellation and no next payment. For example
  `sub_01m96wkqb4jwdey2xmp14f1kwh` has the billing period Dec 6, 2026 to Jan 6, 2027 and
  is scheduled to cancel on Jan 6, 2027. Its saved method is the `4242` test card.
- The evaluation notification destination (a path under the production domain that
  ends at the host `/webhooks/paddle`) is active with 21 subscribed events, and the
  host answers `405 Allow: POST` with `X-Payments-Contract: 1` to a plain GET.

### Results on an isolated sandbox stand

On 11 December 2026 we ran our own GetTok server and payment host on a Linux host
against the Paddle sandbox, with a temporary tunnel as the notification destination,
a separate API key and isolated databases. Every payment below is a real sandbox
charge through the hosted checkout or a real Paddle renewal, not a simulator event.
The stand ran the first draft builds of #26 and #27. Both are merged since; their later
review changes were checked with automated tests, not with another live run.

| Case | Paddle | GetTok |
| --- | --- | --- |
| Purchase, `4242` card | `transaction.completed`, period 19:38:10 to 2027-01-11 | Pending until periodic catch-up scans were added (#27), then one grant with the exact period |
| Purchase, `4000 0027 6000 3184` card | Simulated 3-D Secure, approved, completed | One grant with the exact period |
| Early renewal: billing date moved to 20:32:15 with `do_not_bill` | Charged at 20:33, `origin: subscription_recurring` | With the first draft of #26: old grant ends at 20:32:15, one new grant 20:32:15 to 2027-01-11 20:32:15, one `native_recurring` order; applied at 20:35:53 |
| Cancel at period end through GetTok | `scheduled_change: cancel` at the grant end | `cancel_scheduled`, `cancellationEffectiveAt` equals the grant end |
| Full refund in the dashboard | Refund issued | Grant held with `refund_hold_operation_id` at once, from the refund request |
| Declined renewal: same card, billing date moved to 20:46:41 | Payment `error` with `authentication_failed`, transaction and subscription `past_due` | Purchase `past_due`; no new cycle, grant or order; the paid grant keeps its original end |

Paddle requires a new billing date at least 30 minutes ahead, so a moved billing date is
the shortest real renewal available. A renewal at the natural month end is still not
observed.

### What an accelerated renewal showed

Without #26 an earlier billing date makes Paddle charge a renewal whose period starts
inside the current native grant, and native custody holds it as
`overlapping_paid_period`: the customer pays and gets no allowance until an operator
acts. The same happens when a support agent changes a billing date. The owner chose to
end the old access in that case. #26 ends the current grant at the renewal start, but
only after the successor paid cycle is stored, and keeps every other overlap held. The
code does not see `proration_billing_mode`: it accepts any full-price renewal of the
same purchase and subscription that starts inside the current unheld grant and ends
after it. Moving the billing date earlier with `do_not_bill` is the only qualified
operator action; other proration modes are expected, but not verified, to bring a
separate charge or credit that goes to hold. Work accepted on the old grant after the
renewal start still settles on its own paid cycle, and a refund or dispute of the
renewal gives the old grant its paid end back. The stand result above is from the first draft of #26.

### Target

Done on the stand: one real early renewal with exactly one successor cycle and grant,
and one real failed renewal with no grant. Still open: one renewal at the natural
period end, whose new grant must start exactly at the previous end.

### Steps

1. Keep the evaluation deployment, its SDK workers and reconciliation timer running
   through the renewal date. New checkout can stay disabled; evidence custody does not
   depend on it.
2. Successful renewal, option A (recommended, no new checkout): in the sandbox
   dashboard choose "Don't cancel subscription" on one unrefunded evaluation
   subscription, for example `sub_01m96wkqb4jwdey2xmp14f1kwh`. Record this as an
   operator dashboard action. Native receives the newer lifecycle observation.
   Paddle then bills the saved test card at the natural period end.
3. Successful renewal, option B: open checkout for the 47300 profile for one fresh
   purchase and wait one calendar month. This also re-checks the first purchase on
   the current revisions.
4. Failed renewal (done on the stand, see the table above): buy one fresh subscription with Paddle's documented
   "Initial success, subsequent decline" card `4000 0027 6000 3184`
   ([Paddle test cards](https://developer.paddle.com/concepts/payment-methods/credit-debit-card)).
   The first payment grants one period; the renewal must leave `past_due` lifecycle
   evidence and no new grant, wallet debit or held paid cycle.
5. After each renewal, verify with read-only queries: one Paddle transaction with origin
   `subscription_recurring`, one SDK delivery and native receipt, one new
   `gettok_native_paid_cycles` row, one new grant with `starts_at` equal to the previous
   `expires_at`, one new `native_recurring` order, and unchanged older grants and usage.
6. Schedule cancellation again through the existing GetTok management action and
   confirm the next scheduled end matches the new grant end.

### Test plan

- Existing PostgreSQL coverage stays the regression net:
  `TestNativePaymentsRenewalReorderAndAdverse`, `TestNativePaymentsPastDueDoesNotRenew`,
  `TestNativePaymentsImmutableGrantAndOverlap`, `TestNativePaymentsCalendarLengths`.
- #26 adds coverage for the early billing-date change:
  - the guard probes in `TestNativePaymentsImmutableGrantAndOverlap`
  - held overlaps in `TestNativePaymentsEarlyRenewalHoldsOtherOverlaps` and
    `TestNativePaymentsEarlyRenewalOtherPurchaseHeld` (other purchase, two grants,
    held grant)
  - `TestNativePaymentsEarlyRenewalAdverseRestoresPredecessor`: refund of one early
    renewal, a conflicting delivery of the renewal, and two stacked early renewals
    refunded one by one
  - `TestNativePaymentsEarlyRenewalRefundReopensPredecessor` on dates around now:
    early renewal, the real expiry job, refund, then the funding handoff and an
    admission on the restored grant
  - `TestNativeEarlyRenewalSettlesDelayedWork` for work accepted before the renewal
    evidence arrives

## 2. Desktop journey on the merchant offer terms

### Current state

The merchant 47300 offer binds `gpt-4o-mini` with 65,536 input bytes, 1,024 output
tokens and USD 0.10 per request. The joined synthetic journey uses larger synthetic
terms. Its last green run
([run 48420981455](https://github.com/get-tok/get-tok/actions/runs/48420981455), artifact
`upstream-observations.json`) recorded 36 actual upstream calls from Desktop OpenCode:

| Measure | Observed | Merchant limit |
| --- | --- | --- |
| Requested output cap | 32,000 or 8,192 tokens on every call | 1,024 |
| Request size, median | 10,189 bytes | 65,536 |
| Request size, maximum | 149,812 bytes | 65,536 |
| Calls above 65,536 bytes | 12 of 36 | 0 allowed |

Native admission refuses a client output cap above the purchased maximum instead of
lowering it ([native_gateway.go](../../backend/internal/app/native_gateway.go), the
`max_completion_tokens` normalization). Every Desktop request would therefore be
refused under the merchant terms, and a third of them would also fail the byte limit.
The native models resource does not expose request limits, so Desktop cannot tell
OpenCode to stay within them
([openapi.json](../../integrations/native-client/openapi.json), `NativeModel`).

### Options

| Option | Change | Reliability | Confidence |
| --- | --- | --- | --- |
| A. Offer version 2 with 256 KiB input and 16,384 output tokens, plus Desktop declaring the `gpt-4o-mini` output limit in its GetTok provider configuration (recommended) | Catalog and host offer replaced; existing purchases keep their terms; small Desktop configuration change | 8/10 | 7/10 |
| B. Expose purchased limits in `NativeModel` and make Desktop write OpenCode `limit.output`/`limit.context` | Native client minor release, Desktop change, OpenCode behavior check | 7/10 | 6/10 |
| C. Clamp oversized client caps on the server | Changes the reviewed admission rule | 5/10 | 7/10 |
| D. A model with a larger output limit, such as `gpt-4.1-nano` (32,768) | New reviewed catalog revision and tariff | 6/10 | 6/10 |

The purchased output maximum cannot go above the model's own output limit: a larger
value would sell requests the upstream rejects. Version 2 alone therefore admits the
8,192 cap but still refuses Desktop calls that ask for 32,000 tokens.

Rough cost check for option A, assuming `gpt-4o-mini` list rates of USD 0.15 input and
USD 0.60 output per million tokens (re-check against the qualified route's tariff):
262,144 input tokens in the worst case plus 16,384 output tokens is about USD 0.049,
under the current USD 0.10 ceiling. The offer uses `groupRates` `{"1": 1}`, so the
allowance is charged at the upstream tariff with no markup (see risks). The exact ceiling must still go through the
production price resolver, including cache buckets.

### Steps

The offer part of option A is merged in get-tok/get-tok#23 as the sandbox offer version
2; production terms still need the owner approval in step 1. The Desktop cap is a separate change. The embedded catalog also gives `gpt-4o-mini` a priority tier,
which makes the native text cost upper bound refuse it; check that before running the
journey against a real route.

1. Owner approves the new offer terms (input bytes, output tokens, request ceiling,
   outstanding admissions, allowance).
2. With checkout disabled, replace the version 1 entry with version 2 in both the
   reviewed native catalog and the host `offers`, keeping the same offer ID, plan and
   provider price, then restart both and enable checkout again. Both catalogs refuse a
   repeated offer ID, so the two versions cannot run side by side. Existing purchases
   keep the terms snapshot saved with their order, including on renewal; a version 1
   subscriber moves only by cancelling at period end and buying version 2 after the
   paid period ends. Never edit saved purchase terms.
3. Make Desktop send at most 16,384 output tokens for `gpt-4o-mini`.
4. Run the joined Desktop journey with the merchant catalog and the synthetic
   upstream on the Desktop revision under test. Record bytes, caps and refusals.
5. With an authorized test-only route, repeat once against the real model and compare
   measured cost with provider billing (this is the DeepInfra or OpenAI route item in
   the subscription runbook).

### Test plan

- Joined journey with merchant terms: lead and teammate replies, read tool round trip,
  Usage, exhaustion refusal without an upstream call.
- Negative case: an explicit client cap above the offer maximum is still refused.

## 3. Production checkout and SDK acceptance

### Status on 12 December 2026

- No released SDK exists to pin: the only GitHub releases are `v0.1.0` and `v0.2.0`
  (pre-releases), nothing is published on npm, and `c69b004` (2 commits ahead of and
  1 behind SDK `main`) is still only on the branch of the open draft SDK PR #34.
- The current head of that PR, `1c974fd`, fails `scenarios (24.22.1)` in three
  cases: lost Paddle cancellation replies, the manual-collection hold, and the
  provider profile end to end. The log shows `Query read timeout` (`commit_unknown`)
  followed by `outcome_unknown`, and `scenarios (26.12.1)` passes. That points to
  database timing on the runner rather than a contract failure, but it is not proven;
  the job needs a rerun and a green result before a release.
- So item 3 cannot move to a released pin yet. The GetTok side stays as is until the
  SDK release exists; the change is then one PR (step 1 below).

Only the owner can do these:

- Paddle live account onboarding and verification for the merchant.
- Live product and price for the approved offer version, live notification
  destination with the 21 SDK events, live API key with `notification.read` and the
  subscription and adjustment permissions the host needs, and the live client token.
- Approve the production offer terms and the allowance versus net revenue (see risks).
- Approve merging the SDK PR and cutting the release tag.
- Decide when native routes and the host go live on the production origin.

### Current gates

| Gate | Location | Behavior |
| --- | --- | --- |
| Checkout environment | [native_payments.go](../../backend/internal/config/native_payments.go), `validateProfile` | `checkout_enabled` requires a catalog and an admitted profile for the environment |
| Admitted profiles | same | Sandbox: `synthetic_usd_v1`, and `paddle_sandbox_evaluation_47300_v1` for application `gettok` and merchant `47300`. Production: only `paddle_production_285500_v1` for application `gettok` and merchant `285500` |
| Production custody | [native_recurring.go](../../backend/internal/payment/native_recurring.go), `ValidNativePaymentScope` | Production Paddle evidence custody is already accepted |
| Host scope | [payments-host main.ts](../../integrations/payments-host/src/main.ts) | Core `assertScope`; Paddle production is not refused by the host |
| SDK artifacts | [vendor/source.json](../../integrations/payments-host/vendor/source.json) | `kind: unreleased_source_candidate`, `npmPublished: false`, version `0.5.1` |
| Production origin | `https://gettok.org` | Native routes answered 404 on 11 December 2026; native payments are not deployed there |

The pinned SDK revision `c69b004` passed all SDK checks, but it lives only on the
SDK draft PR branch `fix/paddle-webhook-completeness`, whose later head has the red
Node 24 scenarios described above.

Update 13 December 2026: the table above records the 12 December state. Payments SDK
0.7.0 is released (tag `v0.7.0`, revision `b6eb7318fe`, published to npm), and the
payments host now pins it as `kind: release_source`, `npmPublished: true`, so the SDK
part of step 1 below is done.

### Steps

1. SDK: make the draft SDK PR green on both Node lines, merge it, and cut a tagged
   0.x release with archives built from the tag. Then update `vendor/source.json`
   (released kind, tag revision, digests), the SDK checkout revision in
   `native-subscriptions.yml`, and the host lockfile in one GetTok change.
2. Live merchant: the five live products and prices exist (seller 285500), the live
   notification destination and the host API key exist, and the tax mode is decided
   (`location`). Still open: the checkout destination and the deployment bindings
   ([live merchant](native_gettok_paddle_live.md)).
3. Code: done. `paddle_production_285500_v1` binds application `gettok`, merchant
   `285500` and `environment: production`; the live examples carry the five prices,
   and `checkout_enabled` follows `GETTOK_NATIVE_CHECKOUT_ENABLED`, false by default.
4. Deploy native routes and the host on the production origin with checkout disabled
   and periodic catch-up scans enabled (`catchUpScan`, get-tok/get-tok#27), run custody
   and recovery checks, then open checkout and make one owner-paid purchase first.
   There is no allowlist: the switch opens checkout for every signed-in user.

## Risks

- Billing-date changes used to strand paid renewals in a held state. The owner chose to
  end the old grant at the new period start, which changes the immutable-period rule.
  get-tok/get-tok#26 implements it with a guarded migration that needs a real
  successor paid cycle and settles accepted work on the immutable paid cycle. When the
  renewal is refunded or disputed it restores the old end and, through the status fix
  in the same change, reopens a grant the expiry job already marked expired; without that
  fix the restored time could not be used. The code cannot see the proration mode, so
  only `do_not_bill` is the qualified operator action; other modes are expected to
  bring a separate charge or credit that goes to hold.
- The Payments SDK publishes a new evidence revision for every scan observation, even
  when nothing changed, and GetTok keeps a receipt for each (measured on 0.5.1; the 0.6.0,
  0.7.0 and 0.8.0 changelogs leave it unchanged). With a 60 second catch-up
  interval and a 2 hour window one sandbox purchase collected over 300 identical
  revisions in 20 minutes. #27 scans each event type separately and chains windows
  from the stored previous end with the SDK `nextReconciliationWindow`, so each event is
  read by two to four windows; #31 also retries gaps older than the chain head
  after a restart. The real fix is an SDK change that skips unchanged observations.
- Any adjustment, including a refund that is only requested, holds the grant at once,
  and a later positive message cannot clear it. That is safe for money, but a rejected
  refund then needs an operator. The buyer `current` view still shows the purchase as
  `cancel_scheduled` with the old `paidUntil` while the grant is held.
- The `4000 0027 6000 3184` card asks for a simulated 3-D Secure approval on the first
  payment in the current sandbox (`sandbox-pspmock.paddle.com`, Approve or Fail).
  Automated checkout runs need to answer it.
- Allowance versus net revenue: the sandbox price is USD 20 including tax. For the
  observed buyer with 20% tax, the net amount is USD 16.67 before Paddle fees, below
  the USD 20 allowance measured at actual cost. With `groupRates` `{"1": 1}` there is
  no markup, so only unused allowance leaves a margin; a margin needs a larger group
  rate or a smaller allowance in a reviewed revision.
- The evaluation deployment shares the production domain through a path prefix. Keep
  its credentials and databases isolated and remove it after the renewal checks.
- Option C in item 2 weakens a reviewed admission rule; prefer A or B.

## Changes proposed alongside this plan

#20, #23, #26, #27 and #31 are merged (merge commits `8c140ac88`, `b173ffae4`,
`796c036b9`, `52806a479` and `0354af315`). The review follow-up #32 is a draft PR and is
not merged.

| PR | Change |
| --- | --- |
| get-tok/get-tok#20 (merged) | Native orders are left out of the legacy order expiry query, so abandoned native checkouts no longer retry provider resolution and write a misleading cancellation-failure audit |
| get-tok/get-tok#23 (merged) | Merchant 47300 sandbox offer version 2 replacing version 1, output capped at the 16,384 `gpt-4o-mini` limit (item 2, option A without the Desktop part) |
| get-tok/get-tok#26 (merged) | An early renewal of the same subscription ends the current grant at the renewal start, bound to a stored successor cycle, with settlement on the paid cycle and restore after an adverse renewal (item 1 and the first risk) |
| get-tok/get-tok#27 (merged) | The payment host runs periodic catch-up event scans per event type, chained from the stored previous window end, with gap retries; without them a real purchase whose event was not listed yet stayed pending |
| get-tok/get-tok#31 (merged) | Follow-up to #27: after a restart the host tracks and retries every unfinished catch-up scan in the lookback, not only the chain head |
| get-tok/get-tok#32 | Follow-up to #23: a test that the startup output-limit check is registered, and its upgrade note |

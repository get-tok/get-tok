# Paddle completion plan for native GetTok subscriptions

Status: in progress, updated 11 December 2026 with real sandbox results. Baselines: GetTok `5bc50e618e274da63540fa6d56bf1cdb672984ad`,
Desktop `feat/provider-migration-stage-1` at `bc1554bc7e5fbe3dc6eb6ea5c5d5a9d15ce793fc`,
pinned Payments SDK `c69b004d5822c34c4ce11966333745eeddb24b45`.

This plan covers the three Paddle items that are still open after the merchant 47300
sandbox evaluation. NOWPayments and the Desktop binding-restore defect are tracked
separately and are out of scope here.

| Item | Current state | Blocking reason |
| --- | --- | --- |
| 1. Actual monthly renewal | Real early renewal and real declined renewal PASS on an isolated stand with #26 and #27; natural month-end renewal not observed | Paddle sandbox has no clock control; the shortest real renewal is a billing date 30 minutes ahead |
| 2. Desktop journey on merchant terms | NOT QUALIFIED; offer version 2 proposed in #23 | Desktop OpenCode requests exceed the version 1 limits on every call |
| 3. Production checkout and SDK acceptance | Refused by configuration; SDK pin is still an unreleased candidate | No SDK release to pin; needs a reviewed production profile and live merchant inputs from the owner |

## 1. Actual monthly renewal

### Current state

- Native paid cycles keep exact provider bounds. A new cycle that overlaps any
  existing native grant for the payer is held with `overlapping_paid_period`
  ([native_evidence.go](../../backend/internal/payment/postgres/native_evidence.go), `applyEvidence`).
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

| Case | Paddle | GetTok |
| --- | --- | --- |
| Purchase, `4242` card | `transaction.completed`, period 19:38:10 to 2027-01-11 | Pending until periodic catch-up scans were added (#27), then one grant with the exact period |
| Purchase, `4000 0027 6000 3184` card | Simulated 3-D Secure, approved, completed | One grant with the exact period |
| Early renewal: billing date moved to 20:32:15 with `do_not_bill` | Charged at 20:33, `origin: subscription_recurring` | With #26: old grant ends at 20:32:15, one new grant 20:32:15 to 2027-01-11 20:32:15, one `native_recurring` order; applied at 20:35:53 |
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
acts. The same happens when a support agent changes a billing date or a paused
subscription resumes early. #26 ends the current grant at the renewal start for that
one case and keeps every other overlap held; the stand result above is with #26.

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
- `TestNativePaymentsEarlyRenewalHoldsOtherOverlaps` and the updated
  `TestNativePaymentsImmutableGrantAndOverlap` in #26 cover the early billing-date change.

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
| A. New merchant offer version with 256 KiB input and 32,000 output tokens (recommended) | Catalog and host offer only; existing purchases keep their terms | 8/10 | 8/10 |
| B. Expose purchased limits in `NativeModel` and make Desktop write OpenCode `limit.output`/`limit.context` | Native client minor release, Desktop change, OpenCode behavior check | 7/10 | 6/10 |
| C. Clamp oversized client caps on the server | Changes the reviewed admission rule | 5/10 | 7/10 |

Rough cost check for option A, assuming `gpt-4o-mini` list rates of USD 0.15 input and
USD 0.60 output per million tokens (re-check against the qualified route's tariff):
262,144 input tokens in the worst case plus 32,000 output tokens is about USD 0.06,
under the current USD 0.10 ceiling. The exact ceiling must still go through the
production price resolver, including cache buckets.

### Steps

Option A is proposed in get-tok/get-tok#23 as offer version 2; it still needs the owner
approval in step 1. The embedded catalog also gives `gpt-4o-mini` a priority tier,
which makes the native text cost upper bound refuse it; check that before running the
journey against a real route.

1. Owner approves the new offer terms (input bytes, output tokens, request ceiling,
   outstanding admissions, allowance).
2. Add the new offer version to the reviewed native catalog and the host `offers`.
   Never edit saved purchase terms.
3. Run the joined Desktop journey with the merchant catalog and the synthetic
   upstream on the Desktop revision under test. Record bytes, caps and refusals.
4. With an authorized test-only route, repeat once against the real model and compare
   measured cost with provider billing (this is the DeepInfra or OpenAI route item in
   the subscription runbook).

### Test plan

- Joined journey with merchant terms: lead and teammate replies, read tool round trip,
  Usage, exhaustion refusal without an upstream call.
- Negative case: an explicit client cap above the offer maximum is still refused.

## 3. Production checkout and SDK acceptance

### Status on 11 December 2026

- No released SDK exists to pin: the only GitHub releases are `v0.1.0` and `v0.2.0`
  (pre-releases), nothing is published on npm, and `c69b004` is still only on the
  open draft SDK PR #34, which is 2 commits ahead of and 1 behind SDK `main`.
- The red `scenarios (24.22.1)` job on that PR fails with `Query read timeout`
  (`commit_unknown`) and an `outcome_unknown` that follows from it. This looks like a
  database timing flake on the runner, not a contract failure, but it needs a rerun
  and a green result before a release.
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
| Checkout environment | [native_payments.go](../../backend/internal/config/native_payments.go), `validateProfile` | `checkout_enabled` requires `environment: sandbox` and an admitted profile |
| Admitted profiles | same | `synthetic_usd_v1`, and `paddle_sandbox_evaluation_47300_v1` for application `gettok` and merchant `47300` only |
| Production custody | [native_recurring.go](../../backend/internal/payment/native_recurring.go), `ValidNativePaymentScope` | Production Paddle evidence custody is already accepted |
| Host scope | [payments-host main.ts](../../integrations/payments-host/src/main.ts) | Core `assertScope`; Paddle production is not refused by the host |
| SDK artifacts | [vendor/source.json](../../integrations/payments-host/vendor/source.json) | `kind: unreleased_source_candidate`, `npmPublished: false`, version `0.5.1` |
| Production origin | `https://gettok.org` | Native routes answered 404 on 11 December 2026; native payments are not deployed there |

The pinned SDK revision `c69b004` passed all SDK checks, but it lives only on the
SDK draft PR branch `fix/paddle-webhook-completeness`. The current head of that draft
PR fails `scenarios (24.22.1)` in Paddle cancellation, manual-collection hold and
provider-profile cases.

### Steps

1. SDK: make the draft SDK PR green on both Node lines, merge it, and cut a tagged
   0.x release with archives built from the tag. Then update `vendor/source.json`
   (released kind, tag revision, digests), the SDK checkout revision in
   `native-subscriptions.yml`, and the host lockfile in one GetTok change.
2. Live merchant: owner completes Paddle live onboarding, creates the live product and
   price for the approved offer, a live notification destination with the SDK event
   set, and an API key with the required permissions including `notification.read`.
3. Code: add one production profile in `validateProfile` bound to application, live
   merchant ID and `environment: production`, with tests for wrong merchant, wrong
   environment and missing catalog. `checkout_enabled` stays false by default.
4. Deploy native routes and the host on the production origin with checkout disabled
   and periodic catch-up scans enabled (`catchUpScan`, get-tok/get-tok#27), run custody
   and recovery checks, then open checkout for a small allowlist first.

## Risks

- Billing-date changes and early resume strand paid renewals in a held state. Options:
  keep the hold and document an operator procedure (safest), or end the old grant at
  the new period start (changes the immutable-period rule). The second option is now
  implemented for review in get-tok/get-tok#26 with a guarded migration; the owner
  still decides whether to take it.
- Payments SDK 0.5.1 publishes a new evidence revision for every scan observation, even
  when nothing changed, and GetTok keeps a receipt for each. With a 60 second catch-up
  interval and a 2 hour window one sandbox purchase collected over 300 identical
  revisions in 20 minutes. #27 caps the overlap; the real fix is an SDK change that
  skips unchanged observations.
- Any adjustment, including a refund that is only requested, holds the grant at once,
  and a later positive message cannot clear it. That is safe for money, but a rejected
  refund then needs an operator. The buyer `current` view still shows the purchase as
  `cancel_scheduled` with the old `paidUntil` while the grant is held.
- The `4000 0027 6000 3184` card asks for a simulated 3-D Secure approval on the first
  payment in the current sandbox (`sandbox-pspmock.paddle.com`, Approve or Fail).
  Automated checkout runs need to answer it.
- Allowance versus net revenue: the sandbox price is USD 20 including tax. For the
  observed buyer with 20% tax, the net amount is USD 16.67 before Paddle fees, below
  the USD 20 allowance measured at actual cost.
- The evaluation deployment shares the production domain through a path prefix. Keep
  its credentials and databases isolated and remove it after the renewal checks.
- Option C in item 2 weakens a reviewed admission rule; prefer A or B.

## Changes proposed alongside this plan

All are draft PRs for review; none is merged.

| PR | Change |
| --- | --- |
| get-tok/get-tok#20 | Native orders are left out of the legacy order expiry query, so abandoned native checkouts no longer retry provider resolution and write a misleading cancellation-failure audit |
| get-tok/get-tok#23 | Merchant 47300 sandbox offer version 2 with Desktop-sized limits (item 2, option A) |
| get-tok/get-tok#26 | An early renewal of the same subscription ends the current grant at the renewal start (item 1 and the first risk) |
| get-tok/get-tok#27 | The payment host runs periodic overlapping catch-up event scans; without them a real purchase whose event was not listed yet stayed pending |

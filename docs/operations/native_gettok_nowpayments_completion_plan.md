# NOWPayments completion plan for native GetTok manual payments

Status: proposal, 11 December 2026. Baselines: GetTok `5bc50e618e274da63540fa6d56bf1cdb672984ad`,
Desktop `feat/provider-migration-stage-1` at `987a8bc2319cf99cbfb92d3b89eb5d059919103c`,
pinned Payments SDK `c69b004d5822c34c4ce11966333745eeddb24b45`, SDK PR #34 head
`1c974fd798673aff91b7c17f484c4c529f0c0830`.

Scope is the manual crypto profile: the buyer pays one period by a single USDT TRC20
transfer and later pays again for the next period. There is no automatic monthly charge.
Paddle and the Desktop binding-restore defect are tracked separately.

| Item | Current state | Blocking reason |
| --- | --- | --- |
| 1. External A0 sandbox evidence | Dashboard and hosted checkout observed; API, signed IPN and recovery NOT RUN | Needs a sandbox API key and the IPN secret in an owner-provided secret file |
| 2. Stock payment host composes NOWPayments | Not started | The pinned SDK archive has no sandbox provider; it exists only on SDK PR #34 |
| 3. Backend keeps a real sandbox transfer address | Implemented and tested locally, not pushed | Review and push decision |
| 4. Paid period visible and usable in Desktop | Synthetic journey only | Same offer-term mismatch as Paddle item 2; Host #982 track not green |
| 5. Product decisions | Open | See the decision list at the end |

## How renewal works for the buyer

This is the behaviour of the current code, not a proposal.

1. The buyer opens the GetTok subscription page and chooses the crypto offer. GetTok
   saves the order and asks the payment host for a direct payment. The page shows one
   instruction: exact USDT amount, network TRC20 and the deposit address.
2. The buyer sends exactly that amount. A signed IPN only wakes the host; the allowance
   is granted after a separate authenticated payment read shows `finished`, the same
   order, the exact crypto amount and the exact USD value. Returning to the page or an
   IPN alone never grants quota.
3. The paid period is one calendar month from the first accepted receipt. This anchor
   is a fixture rule; the owner has not yet chosen between it and the provider paid time.
4. Nothing happens automatically at the end of the month: no reminder, no charge. When
   the period ends the purchase shows as expired and the buy button appears again. The
   buyer pays again, which creates a new order and a new grant that starts when that
   payment is confirmed.
5. The buyer cannot pay for the next month in advance. The payer slot stays occupied
   until the current period has ended, so there is always a gap between expiry and the
   confirmation of the next payment. A second or late payment to an old instruction is
   held for operator review; it is not credited or refunded automatically.

## 1. External A0 sandbox evidence

### Observed on 11 December 2026

Observed in the sandbox dashboard of the owner's sandbox account (`account-sandbox.nowpayments.io`,
read only except one payment link created for this check). Screenshots with addresses
redacted are kept outside the repository.

- The store has an IPN secret, but its store-level webhook URL is empty. Payments
  created from the dashboard therefore send no IPN; the API must pass `ipn_callback_url`
  per payment, which is what the SDK sandbox provider does.
- USDT on the TRX network is offered both in the coin settings and on the hosted page.
- Hosted invoice: payment link `6056103131` (20 USD, fixed rate, order `a0-invoice-20261211-01`).
  Choosing USDT TRX created payment `5734300058`. The invoice ID and the payment ID are
  different identities, as the SDK already assumes.
- The deposit address was a 34 character TRON address that passes Base58Check with
  version byte `0x41`. The sandbox therefore issues addresses that look payable on
  mainnet, so every test screen must say that no real funds may be sent.
- The asset step quoted 20.034039 USDT, the deposit step then asked for 24.822984 USDT
  for the same 20 USD. The deposit step had a 20 minute timer. The amount that counts
  is the one returned with the created payment, never an earlier estimate.
- Without any deposit the sandbox moved the hosted payment to `finished` within about
  one minute. The dashboard shows `Actually paid 0 USDT` and `Outcome price N/A` for it.
  Earlier sandbox payments from 6 December show the same zero for `partially_paid`.
- Each payment detail offers "Change status to finished" (for waiting or partial
  payments) and "Send IPN notification". Both are useful to drive a waiting payment and
  to replay an IPN.
- `GET https://api-sandbox.nowpayments.io/v1/status` answers 200 from the Hetzner worker;
  authenticated routes answer 403 without a key.

### Most important open risk

The SDK completes a payment only when `actually_paid` equals `pay_amount` and
`actually_paid_at_fiat` equals the USD price. If the API also reports zero for a
sandbox `finished` payment (as the dashboard does), the SDK will hold every sandbox
payment as contradictory and no sandbox payment can produce a grant. That is correct
for real money, but it means the sandbox cannot exercise the paid path end to end.
The first API read below answers this.

### Still NOT RUN

Direct payment through the SDK sandbox provider, a genuine signed IPN and its signature
check, the separate API read of the paid amount, the `failed` and `partially_paid`
cases, expiry, overpayment (the sandbox has no case for it), IPN redelivery after a
lost ACK, replay, list and pagination.

### Prepared runner

A loopback receiver records raw IPN bytes and the `x-nowpayments-sig` header and can
answer HTTP 500 to the first N deliveries of a payment to simulate a lost ACK. A
temporary public HTTPS tunnel forwards to it. A driver built against SDK PR #34 uses
`createNowPaymentsSandboxProvider` for checkout, `readTransactionInput` for the separate
read, and `verifySandboxIpn` plus the documented HMAC-SHA512 algorithm for every
captured IPN. Wallet addresses are reduced to length and checksum validity in reports.
Secrets come from a mode 600 file and are never printed.

Order of runs, one POST per case and no automatic retry:

1. Coin and minimum checks for `usdttrc20`.
2. SDK checkout of 20 USD, then "Change status to finished" in the dashboard. Expect a
   signed IPN, then compare the provider read with the SDK completion rule.
3. Same with the first two deliveries answered 500; record redelivery timing from the
   store "recurring notifications" setting, then press "Send IPN notification" once
   for a replay.
4. `case=failed` and `case=partially_paid` through the collector; confirm they stay
   held across a later positive read.
5. Leave one payment waiting past the 20 minute window and read its final status.

## 2. Stock payment host composes NOWPayments

`integrations/payments-host/src/main.ts` composes Paddle only. `runtime.ts` already
accepts one isolated `manual` scope (`ManualScopeOptions`) with its own schemas,
producer namespace and credentials, and routes `/webhooks/nowpayments` with the
`x-nowpayments-sig` header. The missing part is configuration and composition.

1. Land SDK PR #34 or an SDK release that contains `createNowPaymentsSandboxProvider`
   (commits `a5cecfe` and `2c1dfed`). This is the same vendor bump as Paddle plan
   item 3, so do it once. Re-vendor with `pnpm sdk:prepare` and move
   `@agent-teams/payments-nowpayments` from devDependencies to dependencies.
2. Add an optional `manual` block to the host JSON: NOWPayments scope (sandbox only),
   producer namespace, consumer ID, payment and job schemas, native callback URL ending
   at `/internal/payments/evidence/nowpayments`, webhook endpoint ID, public IPN URL
   ending at `/webhooks/nowpayments`, `feePaidByUser` with no default, and one-time
   fixed-quote offers.
3. Read four new secrets: manual service and callback bearers,
   `GETTOK_PAYMENTS_NOWPAYMENTS_API_KEY` and `GETTOK_PAYMENTS_NOWPAYMENTS_IPN_SECRET`.
   Start without them when the block is absent, so Paddle-only deployments do not change.
4. Missing IPN recovery. The manual scope has no reconciler, so a lost IPN leaves the
   purchase pending until NOWPayments redelivers or an operator acts. Add a bounded
   periodic authenticated read of pending manual operations through the existing SDK
   worker (`readTransactionInput` already exists). This is the one real design gap.
5. Tests: config parsing and refusal of production scope, packed consumer, and the
   existing service integration test switched to the sandbox factory with an injected
   transport.
6. Deployment: add the `/webhooks/nowpayments` route next to the Paddle evaluation
   route, keep manual checkout disabled until item 1 passes.

## 3. Backend keeps a real sandbox transfer address

Implemented on local branch `feat/nowpayments-sandbox-transfer` (commit `cc38ee216`),
not pushed. A new manual profile `nowpayments_sandbox_evaluation_v1` lets the native
store keep a provider-issued TRON address after Base58Check verification; the synthetic
profile still refuses any payable address, and the policy cannot be selected for
production custody. The purchase page shows the sandbox instruction with a warning not
to send real funds. Checks run on the Hetzner worker: unit tests, `go build ./...`,
`go vet`, all `TestNativePayments*` integration tests on PostgreSQL 18, the frontend
spec, `vue-tsc -b`, ESLint and Prettier.

## 4. Paid period visible and usable in Desktop

Desktop does not take part in the crypto payment. It reads the GetTok allowance and uses
the GetTok model through the existing managed keys, so the synthetic joined journey
covers the Desktop side of a granted period. Two blockers are shared with other work:

- Paddle plan item 2 applies unchanged: Desktop OpenCode requests exceed the offer
  limits (output caps of 32,000 or 8,192 tokens and request bodies up to about 150 KB).
  The NOWPayments catalog needs the same decision before a real grant is useful.
- The Host track of PR #982 is not green yet, so a full run on the fresh Desktop branch
  was not attempted here.

## 5. Owner decisions

1. Sandbox paid value: if the API confirms zero `actually_paid` for sandbox payments,
   choose between (a) keeping the strict rule and proving the grant path only with the
   synthetic transport, (b) a sandbox-only rule that trusts `finished` plus `pay_amount`,
   or (c) asking NOWPayments support for a sandbox case that reports a paid amount.
2. Paid-time anchor: provider paid time or first accepted receipt time.
3. `feePaidByUser`: who pays the NOWPayments fee.
4. Under- and overpayment: both are held today. Wallets that subtract a withdrawal fee
   from the sent amount produce an underpayment and the buyer gets no allowance until an
   operator acts. Decide whether a small tolerance or a top-up flow is acceptable.
5. Early renewal and reminders: allow paying the next period before expiry (start at the
   previous end) and send a reminder, or accept the gap.
6. Production: NOWPayments production account, payout wallet, KYC and a production
   profile are outside the current 60% scope.

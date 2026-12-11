# NOWPayments completion plan for native GetTok manual payments

Status: 11 December 2026. Baselines: GetTok `5bc50e618e274da63540fa6d56bf1cdb672984ad`,
Desktop `feat/provider-migration-stage-1` at `987a8bc2319cf99cbfb92d3b89eb5d059919103c`,
SDK PR #34 head `1c974fd798673aff91b7c17f484c4c529f0c0830`.

Scope is the manual crypto profile: the buyer pays one period by a single USDT TRC20
transfer and later pays again for the next period. There is no automatic monthly charge.
Paddle live sandbox work and the Desktop binding-restore defect are tracked separately.

| Item | State | Where |
| --- | --- | --- |
| 1. A0 sandbox evidence | Run against the real sandbox; list and pagination NOT RUN | SDK #36 (`docs/qualification/nowpayments-sandbox-a0.md`) |
| 2. Sandbox paid value | Sandbox reports zero; sandbox-only opt-in added, production unchanged | SDK #36 |
| 3. Real sandbox transfer address | Done | #22 |
| 4. Stock payment host composes NOWPayments | Done, plus lost-IPN recovery | #24 (stacked on #22) |
| 5. Real sandbox payment to a GetTok paid cycle | Passed twice, including recovery after every IPN was lost | #24 live tests |
| 6. Desktop shows the paid period and uses the model | NOT RUN with a real payment | See section 4 |
| 7. Cross-provider cleanup | Small part done | SDK #37, #25; rest below |
| 8. Production | NOT QUALIFIED | Owner decisions below |

## How renewal works for the buyer

This is the behaviour of the code, not a proposal.

1. The buyer chooses the crypto offer on the GetTok subscription page. GetTok saves the
   order, the host creates a NOWPayments payment with a fixed rate, and the page shows the
   exact USDT amount, network TRC20 and deposit address (labelled as a sandbox test).
2. The buyer sends exactly that amount. The allowance appears after the signed IPN wakes
   the host and a separate authenticated read shows the payment finished for the same
   order. If every IPN is lost, GetTok re-reads waiting purchases every 30 seconds.
3. The paid period is one calendar month from the first accepted receipt.
4. Nothing happens automatically at the end of the month: no reminder and no charge.
   When the period ends the purchase shows as expired and the buy button appears again.
   The buyer pays again; the new grant starts when that payment is confirmed.
5. The buyer cannot pay for the next month in advance, so there is a gap between expiry
   and the next confirmation. A second or late payment to an old instruction is held for
   an operator; it is not credited or refunded automatically.

## 1. What the real sandbox showed

Full evidence is in the SDK A0 document. The points that changed the design:

- The sandbox finishes every payment by itself about 70 to 80 seconds after creation,
  without a deposit, and reports `actually_paid` 0. The authenticated GET never contains
  `actually_paid_at_fiat`; the IPN carries it as 0.
- NOWPayments retries an IPN only as many times as the store setting says (it was one).
  After that the notification is gone, which is why the host needed a refresh route.
- Retried IPNs are different bytes from the first one (five fields are dropped), and an
  extra identical delivery can arrive after a 200. Deduplication must not rely on bytes.
- A fixed-rate payment for 20 USD asked 24.817146 USDT while a floating-rate one asked
  19.92775 USDT. That is sandbox pricing, but the fixed-rate premium has to be checked
  in production before choosing the quote type.
- The deposit address is a checksum-valid mainnet-format TRON address even in the sandbox.
- An API key only sees payments created with that key.

Sandbox settings changed for this run: a new API key `gettok-a0-20261211` was created,
the IPN secret was regenerated at 2026-12-11 19:24:39 UTC (the previous sandbox secret is
no longer valid), and recurring notifications were raised from 1 to 3 at one minute
intervals. No payout or production setting was touched.

## 4. Desktop with a real sandbox payment

Desktop does not take part in the crypto payment. It reads the GetTok allowance and calls
the GetTok model through its managed keys. The live tests prove the payment side through
the real Go native store; they don't start the GetTok server, the web page or Desktop.

A joined run on the fresh Desktop branch was not attempted because:

- the Host track of PR #982 is not green (OpenCode install reports `version: null`, and
  a Stop flake is being fixed separately), and the joined stand belongs to that work;
- the Paddle plan item 2 applies unchanged: Desktop OpenCode requests exceed the offer
  limits (output caps of 32,000 or 8,192 tokens, bodies up to about 150 KB), so a real
  grant would refuse every Desktop call until the catalog terms are decided.

Next step once both are resolved: run the existing joined journey with the host configured
for the NOWPayments sandbox (`manual` block, `simulatedSandboxCollection: true`) instead of
the synthetic payment, using the same relay and secrets file.

## 7. Cross-provider cleanup

Done now:

- One raw SHA-256 helper in SDK Core for both adapters (SDK #37).
- One host offer check for both profiles (`validOffer`, in #24).
- Shared Go evidence checks for both cycle validators, a terminal hold for a renewal
  fact on a one-time purchase, and the missing scope check on management writes (#25).

Still open, in order:

1. Make the host scope adapter explicit: one `{provider, verifyWebhook, ingress,
   reconciliation?, offerProfile}` value per provider instead of sniffing option shapes in
   `runtime.ts`. About 120 lines, no behaviour change.
2. Move the strict NOWPayments JSON parser into Core and use it for Paddle webhooks too.
   This tightens Paddle parsing on signed bodies.
3. One bounded body reader in Core for the three slightly different loops (NOWPayments
   client, host transport, host HTTP), adopted by GetTok with the next vendor bump.
4. Align NOWPayments read error codes with Paddle (`validation`, `unauthorized_configuration`,
   `rate_limited` instead of `unavailable` for everything). Diagnostics only.
5. Paddle webhook receipts keep `representationDigest` over the raw body while the retained
   representation is `{rawBody}`, which breaks Core's digest rule if a Paddle notification
   ever needs a wake-read. Fixing it changes stored Paddle receipt identities, so it needs a
   migration plan with the Paddle owner.
6. Keep the USDT TRC20 transfer contract in one place (`contract.json`) instead of the SDK,
   Go and Vue each hardcoding `usdttrc20`.

## Owner decisions

1. Production paid value: the real authenticated read never contains `actually_paid_at_fiat`,
   so the strict rule cannot complete any payment from that read. Options: prove the USD value
   from the fixed-rate quote plus an exact crypto amount, or accept the IPN fiat value after
   a matching authenticated read. Production stays refused until this is chosen.
2. Fixed or floating rate, after checking the real fixed-rate premium.
3. Who pays the NOWPayments fee (`feePaidByUser`; the live runs used `false`).
4. Under- and overpayment: both are held today. Wallets that subtract a withdrawal fee
   create an underpayment and the buyer gets nothing until an operator acts.
5. Paid-time anchor: provider paid time or the first accepted receipt time.
6. Early renewal and reminders, or accept the gap at the end of each month.
7. Desktop offer limits (shared with the Paddle plan).
8. Production NOWPayments account, payout wallet and a production profile.

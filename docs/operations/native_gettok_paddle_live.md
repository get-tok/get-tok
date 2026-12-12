# Live Paddle merchant for native GetTok subscriptions

Status on 12 December 2026: the live merchant is bound in code and configuration
examples, and production checkout stays **closed**. Opening it is one GetTok
environment variable, `GETTOK_NATIVE_CHECKOUT_ENABLED=true`, after the open owner
inputs below are done. Nothing here creates Paddle objects, charges a card or
decides tax and margin.

## Live catalog

Read in the live Paddle dashboard on 12 December 2026 (read only). The live seller
ID is `285500`. Each product has exactly one active price.

| Plan | Product | Price | Amount | Native offer |
| --- | --- | --- | --- | --- |
| Lite | `pro_01m9kngp8g485vfmjarhhhfj06` | `pri_01m9knmc41ty0bxp01axxa4fjc` | USD 6 / month | `gettok-lite-monthly-usd6` |
| Standard | `pro_01m9knmzkp5fvfy4091ak94df7` | `pri_01m9knp6xx4k3vmw7eb3ks8dvb` | USD 16 / month | `gettok-standard-monthly-usd16` |
| Pro | `pro_01m9knptc2qz6wv2atg3kj63zx` | `pri_01m9knqgnem8nedbtq771vad8f` | USD 50 / month | `gettok-pro-monthly-usd50` |
| Pro Plus | `pro_01m9knr4x53p92rdwshshtqn35` | `pri_01m9knrntphe0aec2gdsk67hmk` | USD 100 / month | `gettok-pro-plus-monthly-usd100` |
| Max | `pro_01m9knsb45w8f44ns3ekzswbn6` | `pri_01m9knsw2enq6ywjctcth5t2dx` | USD 200 / month | `gettok-max-monthly-usd200` |

All five prices: recurring monthly, USD base price, no trial, no country prices,
quantity 1 to 999999 (the SDK always sends quantity 1), product tax category
"Standard digital goods", sales tax "Automatic based on location". The account
default sales tax is also "Automatic based on location".

Every offer is version `1` with policy `gettok-live-text-v1`, benefit slot
`native_allowance`. After the first live sale, changing an offer means a new
version or policy in both the native catalog and the host offers; never edit
terms that buyers already purchased.

## Files

| File | Use |
| --- | --- |
| [gettok config block](../../deploy/native-payments/paddle-production-285500-v1.gettok-config.example.yaml) | Merge `native_payments` into the production `config.yaml` |
| [native catalog](../../deploy/native-payments/paddle-production-285500-v1.catalog.example.json) | Copy to `/app/data/native-payments/paddle-production-285500-v1.catalog.json` once the plan terms are filled in |
| [host configuration](../../deploy/native-payments/paddle-production-285500-v1.host-config.example.json) | Payment host `GETTOK_PAYMENTS_CONFIG`, with the live destination `ntfset_01m9nsqndjyhryfh2zb3635596` as `webhookEndpointId`. Keep it outside the GetTok data directory, read-only for the host, so GetTok cannot change the host scope or offers |
| [host image](../../integrations/payments-host/Dockerfile) | Builds the payment host from the locked graph and vendored SDK archives |

`checkout_enabled: ${GETTOK_NATIVE_CHECKOUT_ENABLED:-false}` keeps checkout closed
when the variable is unset, empty, `false` or `0`; set `true` to open it (`1`, `t`
and `TRUE` also open it). A value such as `yes` or `on` fails configuration loading,
and GetTok does not start. `enabled: true` keeps evidence custody and recovery running while checkout
is closed. The switch opens checkout for every signed-in user at once; there is no
allowlist. The `paddle_production_285500_v1` profile is the
only production checkout profile; it requires application `gettok`, merchant
`285500` and a catalog file, and it cannot share a deployment with the NOWPayments
sandbox scope.

The catalog example keeps `planId`, models, groups, limits and `allowanceUsd` at
zero or empty, so no deployment can sell a plan before its terms are set. With
`enabled: true`, GetTok loads the catalog at startup whether checkout is open or
closed: a missing file or the unfilled example stops GetTok from starting, which
takes down the whole service. Merge the GetTok block only after the terms are
filled in and the catalog file is installed.

GetTok and the payment host talk over loopback (`http://127.0.0.1:8787` and
`http://127.0.0.1:8080/internal/payments/evidence`), because both sides accept only
HTTPS or loopback HTTP for the private bearer traffic. The production compose
therefore runs both containers in one network namespace; see the platform-infra
change for the GetTok project.

## Open owner inputs

These are decisions or account actions; this change does not make them.

1. **Sales tax mode.** Native fulfillment compares the Paddle transaction total
   (tax included) with the catalog amount exactly. With "Automatic based on
   location", Paddle adds tax on top of the price where prices usually exclude tax,
   for example in the United States. Such a buyer pays more than the catalog amount,
   and the paid cycle is held: the buyer is charged but gets no allowance until an
   operator acts. Either set the five prices to "Includes tax", or change and
   requalify the validator to accept tax on top.
2. **Plan terms and margin.** `planId` (a `subscription_plans` row with
   `for_sale=true`), models, groups and group rates, input and output limits,
   outstanding admissions, request cost ceiling, `allowanceUsd` and optional daily
   or weekly limits for each plan.
3. **Checkout destination.** Live Paddle needs a default payment link before it can
   return a checkout URL for an automatic transaction, and that link must be on an
   approved website. On 12 December 2026 neither was set up for GetTok. Request
   hosted checkout access, or approve a GetTok domain and serve a Paddle.js page
   with a live client-side token, then set it as the default payment link.
4. **Statement descriptor.** Confirm the name buyers see on card statements.
5. **SDK release.** The host still pins an unreleased SDK candidate
   ([completion plan, item 3](native_gettok_paddle_completion_plan.md#3-production-checkout-and-sdk-acceptance)).

## Notification destination

The live destination `ntfset_01m9nsqndjyhryfh2zb3635596` was created on 12 December 2026 with the settings
below and then **deactivated**, so Paddle delivers nothing until the payment host
runs. Activate it (Notifications, the destination's actions, Activate) right before
the simulator check. Paddle keeps the destination secret; it is also stored
outside the repository for the production install.

| Setting | Value |
| --- | --- |
| Type | URL |
| URL | `https://gettok.org/webhooks/paddle` |
| API version | 1 (the adapter pins `Paddle-Version: 1`) |
| Traffic | Platform and simulation; simulator events are kept as non-financial diagnostics |
| Events | The 21 events below |

- Transaction: `transaction.created`, `transaction.ready`, `transaction.billed`,
  `transaction.paid`, `transaction.completed`, `transaction.updated`,
  `transaction.revised`, `transaction.canceled`, `transaction.past_due`,
  `transaction.payment_failed`.
- Subscription: `subscription.created`, `subscription.activated`,
  `subscription.trialing`, `subscription.updated`, `subscription.paused`,
  `subscription.resumed`, `subscription.canceled`, `subscription.past_due`,
  `subscription.imported`.
- Adjustment: `adjustment.created`, `adjustment.updated`.

This is the event set the pinned Paddle adapter reads. `payment_method.*`,
`customer.*`, `address.*` and `business.*` are not subscribed: the adapter would
only retain them as unsupported, and a payment-method update arrives as the
completed payment-method change transaction.

The host configuration example already carries the destination ID as
`webhookEndpointId`; the destination secret goes into `GETTOK_PAYMENTS_WEBHOOK_SECRET`.
The host checks the `Paddle-Signature` header against the unchanged body with the
official SDK before durable intake. Send one simulator event and confirm HTTP 200;
a simulator event never grants allowance.

## API key

One live API key, `gettok-payments-host-prod`, exists for the payment host only
(created 12 December 2026, rotatable, expires 12 December 2027). It has transaction
read and write (checkout and reads), subscription read and write (reads, period-end
cancellation, payment-method change), adjustment read (refund and chargeback
scans) and notification read (event catch-up scans), nothing else. Customer portal
sessions are not needed. The key goes into `GETTOK_PAYMENTS_PADDLE_API_KEY` and
nowhere else. Rotate it before it expires; Paddle sends `api_key.expiring` first.

## Secrets

| Variable | GetTok | Payment host | Notes |
| --- | --- | --- | --- |
| `GETTOK_PAYMENTS_SERVICE_SECRET` | yes | yes | Same value on both sides, 32 to 1024 non-space characters |
| `GETTOK_PAYMENTS_CALLBACK_SECRET` | yes | yes | Same value on both sides, different from the service secret |
| `GETTOK_PAYMENTS_PADDLE_API_KEY` | no | yes | Live API key |
| `GETTOK_PAYMENTS_WEBHOOK_SECRET` | no | yes | Live destination secret |
| `GETTOK_PAYMENTS_DATABASE_URL` | no | yes | SDK database, runtime role |
| `GETTOK_PAYMENTS_MIGRATION_DATABASE_URL` | no | yes | SDK database, migration role; `migrate` only |
| `GETTOK_NATIVE_CHECKOUT_ENABLED` | yes | ignored | The checkout switch; absent means closed |

Values never go into the repository, chat, PRs or logs. The platform-infra change
lists the protected file paths and the install commands.

## Opening order

1. Close the open owner inputs and fill in the catalog terms.
2. Create the live API key and the notification destination, and put the
   destination ID into the host configuration; the host needs the destination
   secret to start. Run the host `migrate` command with the migration role, start
   the host and confirm one simulator delivery. Then install the catalog and merge
   the GetTok block with checkout closed.
3. Set `GETTOK_NATIVE_CHECKOUT_ENABLED=true` in the GetTok environment and recreate
   the GetTok container (a plain restart does not reread environment files). Make
   one owner-paid purchase on the smallest plan, check one paid cycle and grant with
   the exact period, then cancel at period end through GetTok.
4. To close checkout again, remove the variable (or set `false`) and recreate the
   GetTok container. Evidence custody, renewals and recovery keep running.

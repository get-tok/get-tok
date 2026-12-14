# Live Paddle merchant for native GetTok subscriptions

Status on 13 December 2026: the live merchant is bound in code and configuration
examples, the plan terms and the tax mode (`location`) are decided, and production
checkout stays **closed**. Opening it is one GetTok environment variable,
`GETTOK_NATIVE_CHECKOUT_ENABLED=true`, after the open owner inputs below are done.
Nothing here creates Paddle objects or charges a card.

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

The offers carry `planRank` 10, 20, 30, 40 and 50 from Lite to Max, the same in
both files. The rank orders plans for [plan changes](native_gettok_plan_changes.md),
which are not offered yet. The gaps of ten leave room for a plan between two
existing ones without renumbering them.

## Files

| File | Use |
| --- | --- |
| [gettok config block](../../deploy/native-payments/paddle-production-285500-v1.gettok-config.example.yaml) | Merge `native_payments` into the production `config.yaml` |
| [native catalog](../../deploy/native-payments/paddle-production-285500-v1.catalog.example.json) | Copy to `/app/data/native-payments/paddle-production-285500-v1.catalog.json` and bind the plan rows and group (see [plan terms](#plan_terms)) |
| [DeepInfra tariff](../../deploy/native-payments/deepinfra-text-v1.models.example.json) | Model catalog supplement with the upstream prices and output limits; point `model_catalog.supplement_file` at it, or merge its entries into the supplement the deployment already uses. Without it the models have no price or output limit: GetTok refuses to start with checkout open and refuses every native request |
| [host configuration](../../deploy/native-payments/paddle-production-285500-v1.host-config.example.json) | Payment host `GETTOK_PAYMENTS_CONFIG`, with the live destination `ntfset_01m9nsqndjyhryfh2zb3635596` as `webhookEndpointId`. Keep it outside the GetTok data directory, read-only for the host, so GetTok cannot change the host scope or offers |
| [host image](../../integrations/payments-host/Dockerfile) | Builds the payment host from the locked graph and vendored SDK archives. Main commits that change the host are published by the [image workflow](../../.github/workflows/payments-host-image.yml) as `ghcr.io/get-tok/gettok-payments-host:sha-<commit>` with a build provenance attestation. Main runs queue, so a commit pushed while another waits can be skipped; a manual run on main builds the current head. Both image jobs must run the actual container through migration, authenticated read, graceful stop and restart on an isolated PostgreSQL with separate migration and runtime roles. Only use the digest from a successful publish job: the job pulls the checked image by digest and verifies its provenance through both GitHub and the OCI registry before printing deployment instructions. Pin by digest, never by tag, and independently check it with `gh attestation verify oci://ghcr.io/get-tok/gettok-payments-host@<digest> --repo get-tok/get-tok --signer-workflow get-tok/get-tok/.github/workflows/payments-host-image.yml --source-digest <commit> --source-ref refs/heads/main --deny-self-hosted-runners`; `--repo` alone would also accept an image signed by any other workflow or branch of the repository. A new package is private until the owner changes its visibility; while private, pulling and verifying need a login that can read packages |

`checkout_enabled: ${GETTOK_NATIVE_CHECKOUT_ENABLED:-false}` keeps checkout closed
when the variable is unset, empty, `false` or `0`; set `true` to open it (`1`, `t`
and `TRUE` also open it). A value such as `yes` or `on` fails configuration loading,
and GetTok does not start. `enabled: true` keeps evidence custody and recovery running while checkout
is closed. The switch opens checkout for every signed-in user at once; there is no
allowlist. The `paddle_production_285500_v1` profile is the
only production checkout profile; it requires application `gettok`, merchant
`285500` and a catalog file, and it cannot share a deployment with the NOWPayments
sandbox scope.

The catalog example carries the approved plan terms but keeps `planId`,
`groupIds` and `groupRates` empty, because they name database records of the
deployment, so no deployment can sell a plan before it binds them. With
`enabled: true`, GetTok loads the catalog at startup whether checkout is open or
closed: a missing file or the unbound example stops GetTok from starting, which
takes down the whole service. Merge the GetTok block only after the plan rows and
group are bound and the catalog file is installed.

GetTok and the payment host talk over loopback (`http://127.0.0.1:8787` and
`http://127.0.0.1:8080/internal/payments/evidence`), because both sides accept only
HTTPS or loopback HTTP for the private bearer traffic. The production compose
therefore runs both containers in one network namespace; see the platform-infra
change for the GetTok project.

The host configuration sets `hostname` to `0.0.0.0` on purpose. The platform
publishes the namespace's port 8787 on host loopback `127.0.0.1:14203` for the
Caddy webhook route, and Docker forwards a published port to the container
interface, not to its loopback, so a `127.0.0.1` listener would never receive
Paddle webhooks there. That wider listener does not open the private API: the host
serves `/v1/*` only to a loopback peer, which is GetTok in the same namespace, and
still requires the bearer, so any other peer gets 404 and can reach only
`/webhooks/paddle`. Caddy forwards only the webhook paths. A deployment without a
published port should keep the default `127.0.0.1`.

<a id="plan_terms"></a>
## Plan terms

The native catalog file is the only source of the plan list, prices and limits
that GetTok enforces. The portal shows each plan's price, allowance and caps from
it through `GET /api/v1/subscriptions/native/offers`; that response does not
include models, request limits or the ceiling yet. The table below records the
decision; when it and the catalog disagree, the catalog wins.
[Native plan versions](native_gettok_plan_versions.md) says how to change them.
Owner decisions of 12 December 2026:

| Plan | Price | Monthly allowance | Parallel requests | Input limit | Request ceiling |
| --- | --- | --- | --- | --- | --- |
| Lite | USD 6 | USD 3.50 | 2 | 512 KiB | USD 1.16 |
| Standard | USD 16 | USD 10 | 4 | 1 MiB | USD 2.18 |
| Pro | USD 50 | USD 33 | 8 | 1 MiB | USD 2.18 |
| Pro Plus | USD 100 | USD 68 | 12 | 1 MiB | USD 2.18 |
| Max | USD 200 | USD 140 | 20 | 1 MiB | USD 2.18 |

1. **Allowance.** USD of upstream cost at the DeepInfra list price (no promotional
   prices), charged with group rate 1. It resets with each paid period.
2. **Daily and weekly caps.** Off. `dailyLimitUsd` and `weeklyLimitUsd` are absent;
   adding them in a new offer version turns them on.
3. **Models.** All plans admit the same seven DeepInfra models, all with tool
   calling: GLM-5.3, GLM-5.3-Flash, DeepSeek-V4-Pro-0813, DeepSeek-V4-Flash-0731,
   MiMo-V2.6-Pro, MiMo-V2.6-Flash and Qwen3-Coder-480B-A35B-Instruct-Turbo.
   The undated DeepSeek-V4-Pro and DeepSeek-V4-Flash and Kimi-K2.6 are left out
   because their DeepInfra output limit is 16,384, below the 32,768 output cap.
   Kimi-K3 and Kimi-K3.1-Pro are left out for now: their IDs resolve to
   Moonshot's own catalog record, so the supplement cannot set their tariff, and
   that record's prices, including cache writes, would raise the request ceiling
   to USD 10.18 and 6.79.
4. **Request limits.** Output cap 32,768 tokens on every plan. The request
   ceiling is 1.5 times the guarded worst request of the dearest model
   (DeepSeek-V4-Pro-0813: every input byte as a token at USD 1.30 per million plus
   32,768 output tokens at USD 2.60 per million), rounded up to a cent.
5. **Tax.** `taxMode: "location"`, matching the live prices ("Automatic based on
   location"): Paddle includes tax in the price in some countries and adds it on top
   in others, such as the United States. Native fulfillment compares the plan price
   before tax, so both cases match the catalog amount and grant the same allowance;
   tax never adds allowance. The catalog accepts `internal` and `location` and
   refuses `external` and `account_setting` at startup. Changing the tax mode of a
   price that has subscribers changes their renewal totals, so do it only with a new
   price and offer version.

   GetTok cannot read these settings itself, and the host API key has no price or
   currency read permission, so check them before opening checkout in the dashboard
   or with a separate read-only key:
   - each of the five prices has `tax_mode: "location"`, the USD base price of its
     plan and an empty `unit_price_overrides`;
   - no automatic currency conversion is enabled. Paddle: "When a currency is
     enabled, Paddle automatically converts prices into it at checkout for customers
     whose local currency it is." A payment in any currency other than USD is held
     for good: charged, no allowance, and only a manual refund settles it;
   - a transaction preview (`POST /transactions/preview`) of the Lite price for a US
     address and an EU address shows the 6.00 USD price with tax added on top in the
     first case and included in the second. The tax-on-top case has only been
     checked with synthetic evidence so far; if Paddle reports it differently, the
     payment is held rather than over-granted.

The upstream tariff and output limits live in the
[DeepInfra tariff](../../deploy/native-payments/deepinfra-text-v1.models.example.json),
separate from the plans. Its keys must stay lowercase: price lookup lowercases
the requested model ID but compares supplement keys as written. A supplement only
fills fields the model catalog lacks, and a group price configuration overrides
both, so the routing group must have no price configuration for these models.
`TestNativeLivePlanTermsMatchTheTariff` loads both files through the production
loaders and fails when a tariff edit breaks a plan's ceiling or output cap, or
when a catalog record starts pricing one of these IDs instead of the supplement.
It reads the repository files; a deployment that merges the entries into its own
supplement repeats that check by hand.

The running service enforces the same rule. With `environment: production`, every
native request and its dispatch require each model's price to be the supplement
record. A remote catalog record for the model (the catalog refreshes from
models.dev every 10 minutes by default), a group price card, a modifier-only card
or a model reference makes GetTok refuse that model's paid requests and log
`native request refused: the model price is no longer the pinned local tariff`,
instead of charging a different price. A request already dispatched before the
change settles at the new price. With checkout open, the same check runs at
startup for every offer, model and bound group, and GetTok does not start when it
fails.

Know three things before opening checkout:

- A running GetTok keeps selling plans after a model loses its tariff; only that
  model's requests are refused. Alert on the log line above and close checkout
  when it appears.
- The startup failure takes down all of GetTok, not only payments, on the next
  restart, including a routine release. Closing checkout lets it start again and
  keep serving retained grants on the models that kept their tariff.
- There is no safe configuration-only way back for a taken-over model. Editing
  the tariff file does not help, because the supplement never replaces a remote
  record, and group configuration is refused. Setting `model_catalog.catalog_url`
  to `""` and deleting the cached `models_dev_catalog_v2.json` does bring the
  supplement record back, but it freezes every model price in GetTok at the
  embedded snapshot. The proper fix is a reviewed code change and a release;
  until then the model stays unavailable on live plans.

Approximate margins with every allowance fully used, after the Paddle fee of
5% + USD 0.50: Lite 1.70, Standard 4.70, Pro 14, Pro Plus 26.50, Max 49.50 USD
when the whole price is revenue. With prices that include 20% VAT the same
margins are 0.70, 2.03, 5.67, 9.83 and 16.17 USD. Up to `maxAccepted` requests
already admitted when the allowance runs out still finish, so the worst month
costs more than the allowance; see [refunds and abuse](native_gettok_refunds.md#max_loss).

## Open owner inputs

These are decisions or account actions; this change does not make them.

The sales tax mode is decided ("Automatic based on location", see Tax above), and
the payment host pins Payments SDK 0.8.0, which reports each line's tax split.

1. **Deployment bindings.** `planId` (a `subscription_plans` row with
   `for_sale=true`), the DeepInfra routing group in `groupIds` and
   `groupRates: {"<group>": 1}` for each plan. The group's channels must send the
   exact model IDs above, without model mapping, and the group must have no price
   configuration for them.
2. **Checkout destination.** Live Paddle needs a default payment link before it can
   return a checkout URL for an automatic transaction, and that link must be on an
   approved website. On 12 December 2026 neither was set up for GetTok. Request
   hosted checkout access, or approve a GetTok domain and serve a Paddle.js page
   with a live client-side token, then set it as the default payment link.
3. **Statement descriptor.** Confirm the name buyers see on card statements.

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

1. Close the open owner inputs, run the price checks under Tax above, and bind the
   plan rows and group in the catalog.
2. The live API key and the notification destination exist, and the host
   configuration example already names the destination; install the key and the
   destination secret, which the host needs to start. Run the host `migrate` command
   with the migration role, start the host, activate the destination and confirm one
   simulator delivery. Then install the catalog and merge the GetTok block with
   checkout closed.
3. Set `GETTOK_NATIVE_CHECKOUT_ENABLED=true` in the GetTok environment and recreate
   the GetTok container (a plain restart does not reread environment files). Make
   one owner-paid purchase on the smallest plan, check one paid cycle and grant with
   the exact period, then cancel at period end through GetTok.
4. To close checkout again, remove the variable (or set `false`) and recreate the
   GetTok container. Evidence custody, renewals and recovery keep running.

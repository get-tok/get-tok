# Native GetTok payment host

This optional private service composes the existing Payments SDK. It owns provider dispatch, verified intake, SDK PostgreSQL custody and SDK delivery workers. GetTok owns browser authorization, native orders, paid grants, allowance admission, usage and settlement. The host introduces no additional payment ledger, queue framework or shared billing service.

The recurring profile is **synthetic USD monthly, one fixed price, quantity one, no trial, discount or zero payment**; GetTok checks the price before tax, so tax may be included in it or added on top, and the Paddle price must charge the plan price in USD with no USD override. A separate **USD one-time direct-payment** profile collects a fixed quote through the private NOWPayments package. Both profiles are disabled by default. `src/main.ts` composes the NOWPayments sandbox provider when the configuration has a `manual` block; the provider pins the sandbox API origin and refuses production scope, so this is a sandbox evaluation, not production collection. GetTok retains all paid-period and grant ownership; no provider adapter owns quota or renewal policy. Synthetic tests do not qualify live collection, merchant mapping, tax configuration, production model pricing, physical PITR or high availability.

## Artifacts and Foundation workflow

The dependency owner is `agent-teams-ai/payments-sdk` at candidate revision `25b5a851daeb53225d409e8aebadd5a3b420f2cd` ([SDK PR 46](https://github.com/agent-teams-ai/payments-sdk/pull/46)). Its local package version remains `0.8.0`, but these archives contain unpublished fixes and differ from the npm and `v0.8.0` release bytes. The host installs three public package archives and the private NOWPayments candidate through explicit local file dependencies. `vendor/source.json` records the exact source and archive digests with `kind: source_candidate` and `npmPublished: false`; installation does not require a new registry release.

The candidate uses Paddle decoder profile 6. It proves first-minute full-price signed pairs with null proration and attributes them to one dispatched change in the billed period; explicit prorated evidence retains its existing path. The official Paddle SDK remains `3.13.0`, and the SDK Drizzle patch is unchanged. The NOWPayments package remains private. There are no private SDK source imports or SDK source edits in this repository. Keep production rollout closed until the owner reviews this candidate and approves a qualified deployment.

Runtimes follow the pinned SDK: Node `>=24.22.1 <25 || >=26.12.1 <27`, pnpm `11.25.0`, TypeScript `7.0.2`. Foundation `4.2.2` is an exact development dependency. This is a private **Service** with one GetTok-owned REST contract, `contract.json`, an authored TS host facade and an authored Go client at `backend/internal/payment/nativehost`. There are no generated leaves, second IDL or placeholder generator.

```sh
git clone https://github.com/agent-teams-ai/payments-sdk /tmp/payments-sdk
git -C /tmp/payments-sdk checkout --detach 25b5a851daeb53225d409e8aebadd5a3b420f2cd
pnpm sdk:prepare /tmp/payments-sdk
pnpm install --frozen-lockfile --ignore-scripts
pnpm sdk:check
pnpm sdk:pack
```

`sdk:check` performs strict compilation, installed Foundation boundary/dev-only/registry checks, transport tests and an external packed consumer. That consumer extracts SDK archives from the packed host, checks their source contract and SHA-256 digests, installs explicit exact overrides and the original patch, hides the author build, resolves public declarations and tests installed behavior. Candidate source metadata must state that its bytes are unpublished. Retain the entire release kit; local archives are not represented as nonexistent registry releases. `sdk:prepare` accepts only a clean exact SDK checkout and repeats its native commands.

Foundation governs all `src` and `tools` TypeScript. Production imports are limited to public payment packages, `pg` and declared Node builtins. Configured local checks establish only their executed scope. Repository CI and branch protection must require the complete checks before adoption is declared complete.

## Private REST boundary

Commands use POST/JSON with a private bearer and fixed `X-Payments-Contract: 1`, `X-Payments-Application`, `X-Payments-Account`, `X-Payments-Environment` headers.

| Route | Exact fields |
| --- | --- |
| `/v1/purchases` | `buyerId`, `offerId`, `requestKey`, `expectedOffer` |
| `/v1/operations/read` | `buyerId`, `operationId` |
| `/v1/purchases/read` | `buyerId`, `intentId` |
| `/v1/subscriptions/read` | `buyerId`, `bindingId` |
| `/v1/subscriptions/cancel` | `buyerId`, `bindingId`, `requestKey` |
| `/v1/subscriptions/payment-update` | `buyerId`, `bindingId`, `requestKey` |
| `/v1/subscriptions/change-plan` | `buyerId`, `bindingId`, `requestKey`, `offerId` |

Cancellation is period-end only. Extra fields, caller prices, immediate cancellation, refunds, broad portals, recovery commands and buyer-free reads are not accepted. The Go facade disables redirects and automatic mutation retries and bounds bodies/deadlines. A lost response remains explicitly uncertain.

A plan change never takes its billing from the caller. The host compares the catalog `planRank` of the target with the plan the binding is paid for now (the SDK's `paidOffer`):

| Target rank | Billing | Effect |
| --- | --- | --- |
| Higher | `prorated_now` | Paddle charges the prorated difference now |
| Same or lower | `next_renewal` | Nothing is billed now; the next renewal bills the target price |
| Missing on either plan | none | `rejected` with `catalog_mismatch`, no SDK call |

A retried request key repeats the billing stored with its first operation, so a retry after an applied upgrade returns the original result instead of `conflict`. Another buyer's binding is `ownership_mismatch`, and the NOWPayments scope answers `unsupported`. The SDK checks the same rule again before it calls Paddle. A successful result means Paddle accepted the change, not that GetTok granted anything; GetTok does not call this route yet.

The route is closed by default and answers `unsupported` until the configuration sets `planChanges: true`. Keep it closed until GetTok grants allowance for `plan_change` facts: an open route lets Paddle charge for an upgrade that GetTok would only hold. Once a plan change has been accepted, the host cannot go back to SDK 0.7; see the upgrade notes.

GetTok retains the native order and full immutable `expectedOffer` before dispatch. Offer `version` and `policyVersion` are strings. Fresh requests must match the server catalog. Existing requests compare their original public SDK intent's offer, preserving lost-response recovery across catalog deployments. SDK outcomes remain `succeeded`, `pending`, `outcome_unknown`, `deferred`, `rejected` or `unsupported`; checkout success does not create a paid native grant.

## Evidence and native commit

`POST /webhooks/paddle` passes bounded raw bytes through official SDK signature verification and durable intake. Its ACK establishes SDK custody. The existing SDK workers independently reduce and deliver evidence to GetTok's private `/internal/payments/evidence` callback with a different bearer credential.

The callback body is SDK canonical JSON **without** its `bodyDigest` field. `X-Payments-Body-Digest` carries that original digest. Go hashes the exact bytes; it does not implement another canonicalizer. `X-GetTok-Purchase-Key` is unpadded base64url UTF-8 of the original public `readPurchase(...).intent.requestKey`. This detached authenticated correlation handles a checkout response lost before GetTok learns the SDK's generated intent. GetTok resolves the exact key, verifies payer and immutable offer and binds the intent once. Buyer plus offer is never an order lookup.

The native transaction commits receipt plus effect, or receipt plus durable held reason, before returning HTTP 200, `X-Payments-Contract: 1` and `{messageId,bodyDigest}`. The host validates both identities. Lost ACKs replay the same receipt. Conflicting bytes or detached keys are retained separately, hold the original affected authority and receive no ACK; original custody is never overwritten.

Native financial identity excludes application/SDK aliases: provider, canonical merchant, environment, subscription and exact paid interval identify the cycle, with scoped transaction uniqueness. Verified money strings, currency, buyer, offer, line and quantity must match the saved native quote. Schema uncertainty, adverse evidence, overlaps and duplicate initial purchases stay held. Lifecycle observations never grant quota. Renewals create their own native order and grant; exact provider bounds are retained for old, current and future periods, with no local monthly replenishment. An adverse original cycle retains its usage and does not erase an unrelated renewal.

## Deployment and lifecycle

`GETTOK_PAYMENTS_ENABLE=true` enables the process. `GETTOK_PAYMENTS_CONFIG` names a bounded server-owned JSON file containing `scope`, stable `producerNamespace`, stable `consumerId`, distinct `paymentSchema`/`jobSchema`, `callbackUrl`, `webhookEndpointId` and immutable `offers`. Optional settings are `hostname`, `port`, `maxConcurrentMutations`, `catchUpScan` and `planChanges` (a boolean that opens the change-plan route, off by default). A monthly offer may carry `planRank`, a non-negative integer that orders plans for plan changes; the native catalog must carry the same value in its `offer`, because a fresh purchase compares the complete offer snapshot.

Environment secrets are `GETTOK_PAYMENTS_SERVICE_SECRET`, distinct `GETTOK_PAYMENTS_CALLBACK_SECRET`, `GETTOK_PAYMENTS_PADDLE_API_KEY` and `GETTOK_PAYMENTS_WEBHOOK_SECRET`. The two private bearer values require 32–1024 non-whitespace characters. `GETTOK_PAYMENTS_DATABASE_URL` supplies the normal pool; `GETTOK_PAYMENTS_MIGRATION_DATABASE_URL` supplies a separate migration role. None of these values belongs in browser/Desktop configuration or inference environments.

The optional `manual` block configures the NOWPayments sandbox scope: its own `scope` (provider `nowpayments`, environment `sandbox`, same application), `producerNamespace`, `consumerId`, distinct `paymentSchema`/`jobSchema`, a private `callbackUrl` ending at `/internal/payments/evidence/nowpayments`, `webhookEndpointId`, the public `ipnCallbackUrl` ending at `/webhooks/nowpayments`, optional `feePaidByUser` (default `true`: the buyer pays the NOWPayments fees on top of the quote; `false`: they come out of the payout), optional `underpaymentToleranceBps` (default 100, at most 500: an accepted crypto shortfall in basis points of the quoted amount; `0` requires the exact amount), optional `simulatedSandboxCollection` and one-time fixed-quote `offers`. It reads four more secrets: `GETTOK_PAYMENTS_MANUAL_SERVICE_SECRET`, `GETTOK_PAYMENTS_MANUAL_CALLBACK_SECRET`, `GETTOK_PAYMENTS_NOWPAYMENTS_API_KEY` and `GETTOK_PAYMENTS_NOWPAYMENTS_IPN_SECRET`. `pnpm migrate` also installs the manual schemas. The NOWPayments sandbox finishes simulated payments with zero collected value; `simulatedSandboxCollection: true` lets such a `finished` payment stand for the full quote and must never be used outside a sandbox evaluation. GetTok's reasons for these defaults are in [Collection policy](../../docs/operations/native_gettok_subscriptions.md#native_collection_policy).

A `manual` block with environment `production` is checked the same way, then refused: `serve` and `migrate` stop with `Production NOWPayments is not available: the Payments SDK has no qualified production NOWPayments provider yet`, and a production block must leave `simulatedSandboxCollection` out. The production example and the steps that remain are in [NOWPayments production profile](../../docs/operations/native_gettok_subscriptions.md#nowpayments_production).

`/v1/purchases/refresh` runs authenticated provider reads for one buyer's purchase. GetTok calls it every 30 seconds for recent waiting one-time purchases, because NOWPayments retries an IPN only as many times as the store setting allows and a lost notification would otherwise never arrive.

```sh
pnpm migrate
pnpm start
```

Migration installs SDK correctness and worker schemas. Normal startup qualifies them and registers the original consumer before opening ingress. The listener defaults to loopback; deployments provide the HTTPS boundary. A deployment may set `hostname` to `0.0.0.0` so a published port reaches the provider webhook path, but private `/v1/*` commands are still served only to a loopback peer and get 404 from any other address. Clients allow cleartext only for explicit loopback fixtures. SIGTERM/SIGINT stop ingress and join both SDK drains before closing the borrowed pool. Failed physical cleanup retains its unresolved-work error and does not prematurely close that pool.

Composition exposes `reconcile(scanId,epoch,query)` for public SDK bounded event/adjustment scans. Their immutable queries/cursors belong to existing SDK custody and queue workers. Operators schedule overlapping required-type windows, wider retention sweeps and relevant adjustment scans only under a qualified API profile. Gaps remain visible; exhausted queries do not prove complete provider history. The default synthetic profile claims no live polling qualification.

### Periodic catch-up scans

`catchUpScan: {"intervalSeconds": 300, "windowSeconds": 600}` makes the host run read-only Paddle event scans at startup and once per interval. There is one chain of windows per event type: `transaction.completed`, which grants periods, and `adjustment.created` and `adjustment.updated`, which carry refunds and chargebacks. Each event type is its own SDK scan; nothing else is listed.

- A window ends on an interval boundary. It starts one overlap (`windowSeconds - intervalSeconds`) before the previous window's end, computed with the SDK's `nextReconciliationWindow`. The window must cover at least two and at most four intervals, so every event is read by two to four windows. Keep the overlap small: Payments SDK 0.8.0 publishes a new evidence revision for every scan observation even when nothing changed, and GetTok retains a receipt for each.
- The previous end is not stored separately. It is the `to` of the newest saved SDK checkpoint of the chain (scan ID `catch-up-<eventType>-<to>`). After a restart the host reads those deterministic IDs back for every boundary within the lookback (`maxLookbackSeconds / intervalSeconds + 1` checkpoint reads per event type, 865 with the defaults). The newest one is the chain head, so the next window starts from the saved end and covers the whole outage, and every unfinished window found is tracked again.
- A checkpoint in `gap` (failed provider read) is logged and redriven with the SDK's `retryScan` after one interval, doubling with the SDK's own failure count up to six hours. This includes gaps older than the head that a restart finds within the lookback; a gap older than the lookback needs an operator retry. Every tick with open gaps logs `Catch-up scan gaps open: N`. The SDK worker resumes running scans as usual.
- A tick is skipped while the previous one is still running; the chain keeps its previous end. Shutdown waits at most ten seconds for a running tick; saved scans resume after restart.

Retention and outages: Paddle keeps events for 90 days ("Events older than 90 days aren't retained", [list events](https://developer.paddle.com/api-reference/events/list-events)). `maxLookbackSeconds` (default 3 days, at most 80 days) bounds how far back the host looks for the previous end. When no earlier window is found within it, which is also what a first start looks like, the host reads the whole lookback once and logs it. After a longer outage the host logs that it skipped older history; an operator then admits a `retention_sweep` event scan through `reconcile(scanId,epoch,query)` for each event type over the missing range while it is still inside Paddle's 90 days. Webhook-triggered scans are not tracked here; the catch-up windows cover the same events.

Warning about the first enable: the first start with this setting finds no earlier window, so it reads the whole lookback (3 days by default) once for each of the three event types. Payments SDK 0.8.0 publishes an evidence revision for every observation, including events it has already seen, so expect about one retained receipt per matching Paddle event in that range for each event type, plus the repeat observations from the overlapping windows that follow. Shorten `maxLookbackSeconds` for the first enable if that volume is a concern.

Without this setting the host only runs the immediate webhook scan below, and a payment whose event Paddle had not listed yet stays incomplete until an operator scan.

After durable intake of a supported verified Paddle `transaction.completed` webhook, the host
admits a bounded event scan before acknowledging the notification. Its stable
checkpoint uses the original event ID and overlapping exclusive time bounds.
Existing SDK workers acquire authenticated API evidence, including when raw
proration fields are missing. A scan-admission failure returns a retryable HTTP
response without discarding the already retained webhook. The HTTP handler
performs no provider read or payment mutation. Periodic scans still cover delayed
API visibility and explicit gaps; immediate grant availability is not guaranteed.
The Paddle API credential needs `notification.read` for event acquisition;
missing permission leaves a visible scan gap and never authorizes fulfillment.

Signed Paddle simulator events are retained as nonfinancial diagnostics. They
create no payment, grant, adverse route or immediate financial reconciliation
scan, including when a payload names an existing paid transaction. Simulator
delivery success does not establish an actual charge or elapsed renewal.

## Independent restore

Use exported `openRecovery(namespace)` and native `NativeStore.ExportReceipts` outside buyer HTTP. Before restoring either database, stop and drain both normal owners and maintain an external deployment fence across process restarts. Keep original scopes, producer namespace, consumer IDs and receipt/effect identities. Restore each complete correctness unit: native orders, purchases, receipts/conflicts, cycles, grants, admissions, settlements and usage together; all SDK correctness tables and durable obligations together.

1. Begin public SDK recovery with retained incident, external-fence, horizon, uncertainty and audit references.
2. Export native receipts in stable message-ID pages, including held and observed custody. Preserve raw bytes/digests/keys. Use public `recoveryCheckpointDigest` for manifests.
3. Complete producer-history and uncertainty scans and every required native manifest comparison. Missing original messages or regressed counters keep recovery fenced.
4. Declare any restored native consumer under its original ID and complete `backfillRestoredConsumer` pages. They reopen original message delivery/ACK obligations without inventing a revision or native effect.
5. Record archive and external-effect coverage with honest limitations. Resume only after all public gates pass, then restart workers and release the external fence. Uncertain monetary operations retain separate reviewed lane holds.

Changing namespaces, deleting selected receipts, omitting known checkpoints or retrying an uncertain charge is not recovery. Public APIs cannot recreate missing immutable history from a newly fetched current provider state. Held conflicts and unsupported facts require owner review; the profile does not invent an administrative override.

## Reproducible qualification

`backend/tools/native-postgres.sh COMMAND ...` creates and joins a new PostgreSQL 18 cluster with durability enabled and separate native/SDK databases. PG, migrations, Go bridge, TS host and test clients run in one process tree. It never selects another developer database. The native migration tool applies the complete existing migration set.

`native_evidence_integration_test.go` exercises real SQL deduplication, renewal reorder, original-only adverse holds, durable conflicts/no ACK, money/buyer/schema/precision rejection, overlap and immutable terms. `native_service_scenario_integration_test.go` is its opt-in Go bridge. `service.integration.test.ts` sends actual Go facade commands through the SDK host, loses a committed ACK and restores each complete owner from a disposable logical `pg_dump`. Native rollback must replay original effect identity; producer rollback below native custody must remain fenced without another provider mutation.

Build the migration fixture with `go build -tags=integration ./cmd/native-payments-migrate`; its command assembly is integration-only and reuses the complete native migration owner.

Supply `GETTOK_NATIVE_SERVICE_BINARY`, `GETTOK_POSTGRES_BIN` and the launcher's database environment to `pnpm test:packed` to require that durable installed lane. Package-only runs visibly skip the database scenario. Record command, source/artifact digests, toolchain and pass/skip/failure results. Focused production-file Go tests do not establish a full GetTok application build, generated Wire graph, Electron launch, live provider qualification or a production deployment.

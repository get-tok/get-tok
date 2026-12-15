# Native GetTok subscription operations

The native Desktop connection and recurring subscription profile preserve the
existing owners of authentication, API keys, payment orders, allowance and Usage.
Enablement is explicit. New checkout can be stopped while payment evidence and
accepted-work recovery continue.

## State and authority

| State | Authority | Required behavior |
| --- | --- | --- |
| Browser authentication | Existing GetTok/Identity authentication | Native approval preserves the applicable sensitive-access policy |
| Application connection | Native Identity grant | Account, installation, client, resource and credential continuity remain bound |
| Recipient key | Existing API Key owner | Pending or revoked native bindings cannot spend, even before key cleanup finishes |
| Paid allowance | Native subscription grant | Only verified paid evidence creates an exact half-open period |
| Provider payment | Payments SDK inside the private host | Only public SDK roles mutate or reconcile the selected payment provider |
| Accepted inference | Existing native settlement transaction | Original payer, grant and policy survive expiry, revocation and renewal |
| Displayed history | Existing Usage owner | Incomplete analytics remain visible as unavailable or pending |

Application connection and paid subscription are independent. Expired or exhausted
allowance does not itself revoke permission to read account status or open the
existing portal. A revoked account or application grant still denies its scoped
operations. Browser redirects and local timers are not payment evidence.

## Native model catalog and product profiles

The native model catalog lists only models that belong to the current paid
grant's permitted Groups and the current account's native Group access. Each
model retains its exact `groupId` for admission and may include `groupName`
as a display label. The name is presentation metadata; authorization always
uses the Group identity and the immutable purchased `GroupIDs`.

A Desktop client may present one Group as its default without a selector, or
offer a profile choice when more than one named Group is available. It must
submit the selected model's exact `groupId` and `subscriptionId` when
creating a managed recipient. The catalog never grants access to a Group that
is absent from the purchased terms. Older clients may ignore the additive
`groupName` field; clients that do not receive a usable label must not invent
one from an identifier or an upstream provider name.

The current catalog resolves one paid grant for the account. It refuses
overlapping usable grants rather than combining their models. Multiple profiles
therefore share that grant's `subscriptionId`, paid period and allowance. The
same model may appear under several Groups; its model ID alone is not a profile
identity. Group names are read from the current authorized Groups, so a rename
appears on the next refresh without rewriting purchased terms. Disabled Groups
and private Groups outside the account's current access disappear even if their
IDs remain in the original purchase.

### Configuring Economy and Standard

Use the existing Group, shared price configuration and subscription offer
owners. These names are operator choices, not reserved values or a new profile
registry:

1. Create the intended Groups and give them customer-facing names, such as
   Economy and Standard. Associate each with the existing eligible providers,
   models and shared retail price configuration. Keep private Groups restricted
   through the ordinary Group access rules.
2. Configure provider procurement estimates in `ProviderStatsPricingRules` and
   customer prices in `PricingConfig`. A provider cost rule does not set the
   customer's retail quote. Review input, output, cache and any request-specific
   units separately; margin depends on the actual workload and provider route.
3. Configure the native offer catalog with every intended Group in
   `terms.groupIds` and an explicit `terms.groupRates` entry for each Group
   (`GroupIDs` and `GroupRates` in the paid-terms contract). Both profiles belong to one paid
   grant and consume its common allowance; changing the selected profile does
   not reset counters or permit wallet fallback. A verified purchase snapshots
   these multipliers. Later Group multiplier edits cannot change that grant's
   retained rates or an accepted completion's attribution.
4. Read the native catalog using the actual account's connection. Confirm the
   labels, repeated model IDs under distinct Groups, exact Group/subscription
   identities and expected unavailable states. A catalog label does not confer
   permission to bind an unpurchased or currently inaccessible Group.
5. Inspect the customer marketplace quote after configuration. Its relative
   cost indicator compares the public text basket within one Group, before
   filtering, and never uses provider costs or discloses margin. The
   [comparison rules](../interfaces/model_catalog_and_marketplace.md#价格展示)
   describe excluded cards and fixed qualitative thresholds.

Existing paid terms with an omitted Group multiplier retain the established
`1.0` fallback. This change does not make legacy terms invalid or rewrite them.
New multi-profile offers should include every multiplier explicitly so their
commercial configuration is reviewable before purchase. Retail tariffs still
follow the deployment qualification and draining rules below; this profile
display does not introduce immutable tariff snapshots or automated repricing.

The subscription portal rereads the allowance list after an accepted native
purchase observation, including an explicit status refresh or purchase recovery.
The allowance read independently determines which paid grants are displayed.
An older list response cannot replace a newer accepted observation.

## Enablement and shutdown

1. Apply the complete production migration set before opening traffic. Migrations
   324 through 326 add native authority, recurring-payment and manual-cycle
   records alongside the existing owners, 335 retains the provider transaction
   a crypto checkout names, 336 links an advance one-time purchase to the
   one it renews, and 337 adds plan change requests with their confirmation
   time, the pending plan and the upgrade amendment record; they do not create
   a second migrator.
2. Configure the canonical native origin and an authority epoch retained outside
   database backups. Remote origins require HTTPS; loopback HTTP is for isolated
   local qualification.
3. Configure independent private-host command and callback credentials through
   their environment references. Provider credentials remain with the SDK host.
4. Keep new checkout disabled until the selected merchant, catalog and request
   profile have been reviewed for the intended test. Select only an admitted
   sandbox profile under [Paddle sandbox evaluation](#paddle_sandbox_evaluation).
   Recurring checkout uses the [live Paddle merchant](native_gettok_paddle_live.md).
   The [NOWPayments production profile](#nowpayments_production) keeps one-time checkout closed,
   and the host refuses a production manual block until qualification.
5. Stop new checkout and affected admissions before draining. Preserve incoming
   payment evidence, accepted completions, measured-work recovery and recipient
   revocation until their retained work has completed or has an assigned operator.
6. Keep `plan_changes` false (the default) until
   [Native plan changes](native_gettok_plan_changes.md) says they may be enabled.
   It opens mid-period plan changes only while `checkout_enabled` is also true
   and the payment host has `planChanges: true`. On the evidence side it alone
   decides whether upgrade charges are granted, lifecycle observations schedule
   downgrades and a renewal at the pending plan is granted. With it off, those
   charges and renewals stay held as `paid_profile_mismatch` and observations
   schedule nothing.

The native inference profile uses a payer-wide outstanding-admission bound, finite
input/output limits and a single upstream attempt. A disconnected or timed-out
request keeps its capacity when dispatch may have occurred. Only a conditional
primary-database check proving no dispatch may release an unused admission.
The qualified model tariff stays fixed while accepted work remains unresolved,
because the existing completion calculator resolves its price after execution.
Before editing that tariff, pause affected admissions, drain or reconcile every
retained operation, and requalify the replacement request profile. Price checks
at admission and dispatch do not replace this deployment condition.

The first text profile normalizes an accepted client output limit to one
`max_completion_tokens` field, which is the required total completion bound.
An explicit client limit is never increased; excessive, null and competing
limits are rejected. Omission selects the purchased maximum. Reviewed reasoning
efforts are `none`, `low`, `medium` and `high`. Route qualification must establish
that the actual provider includes its reasoning work in that bound and prices it
within the accepted exposure profile.

The existing native transport fence rechecks the final provider-facing request
before recording dispatch or invoking the network transport. It requires JSON
Chat, no content encoding, the exact admitted model, bounded input and one
positive total-completion cap no greater than the admitted limit. Removed limits,
alternate protocols and model aliases are refused. Qualify a separate route
before enabling a provider configuration that changes these assumptions; do not
disable this check to accept a provider rewrite. Ordinary non-native requests
retain their existing behavior.

## Periods, coverage and incomplete work

| Observation | Financial result | Operational response |
| --- | --- | --- |
| Verified paid cycle | One immutable native grant with original start/end instants | Keep exact cycle and originating order identity |
| Pending or failed renewal | No new paid grant | Retain the prior paid interval and show the observed lifecycle state |
| Early renewal of the same subscription | The successor paid cycle is stored, the current grant then ends at the renewal start, and one grant covers the exact renewal period | The code accepts any full-price renewal of the same purchase and provider subscription whose period starts inside the current unheld grant and ends after it. It does not see Paddle's `proration_billing_mode`. The qualified operator action is moving the billing date earlier with `do_not_bill`: the full price is charged on the new date and the unused old time is not credited. Other proration modes are expected, but not verified, to add a separate proration charge or credit adjustment; that evidence goes to hold for review. Work accepted before the renewal evidence arrived settles against its own paid cycle. Any other overlap stays held as `overlapping_paid_period` |
| Refund, dispute or conflict on an early renewal | Hold the successor grant and give the predecessor grant its paid end back, with an active status while that end is ahead | The restored end never passes the start of another usable grant of the payer, so a later paid renewal keeps the only allowance for its period. After a conflict the purchase itself is `held`, so the restored predecessor is not usable until an operator resolves the conflict |
| Adverse subscription evidence or an evidence conflict on a canceled subscription (a refund or dispute of one period only holds that period's grant, see "Old-period refund or dispute") | The purchase moves to `held`. If the payer already bought again, `held` would collide with the newer live purchase, so the purchase stays `canceled`; its grants, and any grant a later renewal fact of it creates, get the refund hold instead | `native canceled purchase restricted for operator review` names the purchase whenever it restricts a grant. The held-purchase query below only covers one-time purchases; find these with `SELECT p.id FROM gettok_native_purchases p WHERE p.state = 'canceled' AND EXISTS (SELECT 1 FROM gettok_native_payment_receipts r WHERE r.financial_scope = p.financial_scope AND r.disposition = 'held' AND r.reason IN ('adverse_subscription_evidence', 'evidence_conflict') AND (r.purchase_key = p.request_key OR (r.aggregate_type = 'subscription' AND r.aggregate_id = p.provider_subscription_ref)))`. `native-payments-release` does not handle monthly purchases. Settle the case with the provider first; the review receipts stay held, so every later grant of the purchase is restricted again and any hold cleared by hand applies only to grants that exist |
| Renewal overlapping a held grant | Held as `overlapping_paid_period`, even though the overlapping grant itself is on hold | Known manual-review case, for example when a refund and a renewal arrive out of order; resolve it by hand |
| Period-end cancellation | Future collection stops through the SDK | Existing paid interval and accepted work retain their facts |
| Duplicate delivery | Return the retained matching result | Do not issue another grant or reset counters |
| Conflicting identity/body | Retain the conflicting evidence and withhold ACK | Reconcile the original operation; do not create another purchase |
| Late completion | Settle against its original accepted paid period | Do not borrow a newer grant or wallet |
| Allowance exhausted by concurrent work | Preserve actual cost and explicit operator-covered excess | Stop new affected admission |
| Cost exceeds the qualified request ceiling | Preserve full cost and hold the purchase | Requalify the route before resuming |
| Financial commit fails after measurement | Retain the measured command and retry its original identity | Never repeat inference to reconstruct cost |
| Analytics missing after financial commit | Keep the financial outcome; mark observation incomplete | Repair through the existing Usage owner |
| Old-period refund or dispute | Hold the correlated original grant and preserve incurred usage | Do not remove an unrelated newer paid grant |

Native period counters use the exact purchased interval for 28-, 29-, 30- and
31-day months. Daily and weekly restrictions apply simultaneously; a positive
period remainder does not authorize a request when a shorter window is exhausted.
Generic extension, reset, revoke or chain shifting cannot rewrite paid terms.

Measured-completion recovery is bounded to 25 records per pass and ten automatic
attempts per record. Unrepaired work remains retained for inspection. A stopped
worker or exhausted retry count does not erase the obligation or prove zero cost.
The full native authority must remain enabled until this work has drained.

<a id="native_allowance_refusal"></a>
## Exhausted allowance refusal

A native Chat request whose daily, weekly or paid-period allowance is used up
gets one terminal response, both from the HTTP precheck and from the locked
admission. Desktop reads it to show the plan, when allowance comes back and a
link to the plan page. Any other locked admission failure gets the separate 429
response in the second row; whether it clears depends on its cause.

| Case | Status | `error.code` | `error.type` | Retry |
| --- | --- | --- | --- | --- |
| Exhausted daily, weekly or paid-period allowance | 402 | `native_subscription_allowance_exhausted` | `insufficient_quota` | Never automatic |
| Any other locked admission failure: a full outstanding-admission envelope, a database or central-authority failure, or a grant, key or request the paid terms do not admit | 429 | `NATIVE_ALLOWANCE_UNAVAILABLE` | `rate_limit_error` | A full envelope clears once accepted work settles, and a database or authority failure once that service recovers; the other causes need a new grant or a changed request |

The 402 body keeps the OpenAI error envelope and adds an `error.gettok` object.
The `X-GetTok-Error-Code` header repeats the code.

```json
{"error":{"message":"Your Lite plan reached its limit: monthly usage limit exceeded. The paid period ends at 2027-01-12 10:00 UTC. Manage your plan: https://gettok.example/subscriptions?intent=upgrade",
  "type":"insufficient_quota","param":null,"code":"native_subscription_allowance_exhausted",
  "gettok":{"window":"paid_period","resets_at":null,"period_ends_at":"2027-01-12T10:00:00Z",
    "plan":{"name":"Lite"},
    "upgrade_url":"https://gettok.example/subscriptions?intent=upgrade"}}}
```

1. `window` is the binding window: `paid_period`, `weekly` or `daily`, the same
   names as the native status API. When several windows are full, the one that
   stays closed longest is reported, so a full paid period wins.
2. `resets_at` is the refill inside the current paid period. It is `null` for
   `paid_period`, and for a daily or weekly window whose next refill would
   fall at or after `period_ends_at`, because only a renewal, which may not
   follow, adds allowance after that.
3. `window`, `period_ends_at` and `plan` are `null` together only when the
   refusal has no grant to describe. `upgrade_url` is `null` when native
   authority has no configured origin.
4. `upgrade_url` is the configured `native_client.origin` plus
   `/subscriptions?intent=upgrade`. It opens the plan page, which offers an
   upgrade inside the paid period only while `plan_changes` is on, see
   [Native plan changes](native_gettok_plan_changes.md). Clients open the URL
   as given.
5. The message always contains the phrase `<window> usage limit exceeded`, with
   `monthly` for the paid period. Some runtimes pass only the message text to
   Desktop, and older Desktop builds match that phrase. A refusal without a
   known quota cause says `usage limit exceeded`, never the generic
   `internal error` text.
6. The response has no `Retry-After` header and no numeric identifiers.
   OpenCode 1.19.4-1.19.5 retries errors whose message or body matches its
   retry phrases (`429`, `500`, `502`, `503`, `504`, `524`, `rate limit`,
   `server error`, `overloaded`, `request timeout`, `try again later`,
   `resource exhausted` and similar) and honors `Retry-After`. It also
   compacts the context and sends again when the message looks like a context
   overflow (`too many tokens`, `token limit exceeded` and similar). Either
   would turn this terminal refusal into hidden retries. The gateway keeps a
   copy of both lists (`TriggersClientRetry`). Startup refuses a purchasable
   plan name that matches them, because the refusal repeats the name, and logs
   a warning for a matching `native_client.origin`, such as one with port
   `5000`. Compare the copy with OpenCode's `session/retry.ts` and
   `llm/provider-error.ts` at the new tag before Desktop moves its OpenCode
   pin.
7. Changes to these fields go into the upgrade notes, so Desktop can follow
   them. Ordinary, non-native subscriptions keep their 429
   `USAGE_LIMIT_EXCEEDED` response.

## Backup, restore and rollback

1. Stop new authority, checkout and affected inference before restoring either
   owner. Preserve original payment and completion evidence.
2. Rotate the externally retained native authority epoch before a restored
   GetTok database accepts traffic. Old database rows and stale key caches must
   not revive revoked spend authority. Clients reconnect under the new epoch.
3. Compare original SDK deliveries with native receipt exports using public
   recovery contracts. When GetTok is behind an SDK ACK, arrange republication
   of the original evidence; do not start another purchase.
4. When the SDK is behind native effects, retain the native receipt and grant
   identities and reconcile the original operation. Restoring a producer namespace
   or changing a configuration alias must not create another financial cycle.
5. Reconcile retained admissions and measured completions before reopening the
   affected payer. An expired lease or restored counter is not proof that prior
   provider work did not occur.
6. Use a rollback binary that understands native grants and their authority
   fences. An older binary that treats them as ordinary grants can reintroduce
   wallet fallback or mutable period semantics and is not a safe rollback.

Database backups include the native purchase, receipt, conflict, cycle, admission,
grant, recipient and ordinary financial records together. This does not replace
the SDK's independently owned database backup and public recovery process.
Do not clear a hold, edit a balance or delete a receipt to make recovery look complete.

## Local qualification entrypoints

The repository launcher `backend/tools/native-postgres.sh` owns a fresh loopback
PostgreSQL cluster and runs its command in the same process/network namespace.
It keeps durability enabled and removes only the newly created cluster. The
existing PostgreSQL test helper creates a separate migrated database per test.

Use the package scripts in
[native-client](../../integrations/native-client/package.json) and
[payments-host](../../integrations/payments-host/package.json) for generation,
installed-consumer checks and builds. Exact source baselines, requirement owners,
synthetic parameters and outstanding qualification are recorded in
[the implementation manifest](../../gettok/NATIVE_SUBSCRIPTIONS.md).

The joined fixture loads its fixed synthetic rates through a complete local
models.dev v2 catalog. Supplemental files only fill missing catalog fields, so
they cannot override shipped prices or service tiers. Before Desktop starts,
the fixture reads the original paid terms and checks the effective rates and
exposure through the production pricing functions. See the
[catalog precedence rules](../interfaces/model_catalog_and_marketplace.md#目录价格换算)
when changing these inputs.

Local fixtures do not qualify a real merchant, actual provider notification
configuration or live model route. Record external results separately and leave
them **NOT RUN / NOT QUALIFIED** when authorized sandbox inputs are unavailable.

### Complete joined Linux run

Use a fresh Linux checkout and an ordinary unprivileged test user. The executable
fixture resolves its source checkout at compile time, so keep that checkout in
place until the run finishes. Its Desktop input is the immutable revision in
`.github/workflows/native-subscriptions.yml`, checked out at `desktop-fixture/`.
Do not substitute an installed release or run the Desktop child without the
parent-created private input file.

Prerequisites match that workflow: the Go version in `backend/go.mod`, Node in
`.node-version`, the repository's `.golangci-version`, PostgreSQL 18 client and
server binaries, Redis, OpenSSL, Xvfb, D-Bus, GNOME Keyring, libsecret and Electron's
Linux libraries. Install the declared pnpm version for each package, or use a
version-aware pnpm shim that honors each `packageManager` field. A working local
Secret Service and Unix-domain sockets are required. The run must fail when
secure storage is unavailable; `basic_text` is not an alternative test backend.
Keep the inherited CI and PNPM_HOME values consistent between dependency
installation and this child launch; both fixture hops preserve them. The fixed
fixture upstream port `18423` and default PostgreSQL port `55481` must be unused. This procedure does not select an existing developer database.

Set `GETTOK_REVISION` to the exact published candidate SHA before these commands.
All following blocks belong to the same shell. The fresh source and run paths
are retained for inspection; the last block describes their cleanup.

```bash
set -euo pipefail
: "${GETTOK_REVISION:?Set the exact published GetTok candidate SHA}"
[[ "$GETTOK_REVISION" =~ ^[0-9a-f]{40}$ ]]
native_work="$(mktemp -d /tmp/gettok-native-repro.XXXXXXXX)"
git clone https://github.com/get-tok/get-tok.git "$native_work/gettok"
cd "$native_work/gettok"
git checkout --detach "$GETTOK_REVISION"
test "$(git rev-parse HEAD)" = "$GETTOK_REVISION"
GETTOK_DESKTOP_REVISION="$(sed -n 's/^  GETTOK_DESKTOP_REVISION: //p' .github/workflows/native-subscriptions.yml)"
[[ "$GETTOK_DESKTOP_REVISION" =~ ^[0-9a-f]{40}$ ]]
git clone https://github.com/777genius/agent-teams-ai.git desktop-fixture
git -C desktop-fixture checkout --detach "$GETTOK_DESKTOP_REVISION"
export GETTOK_POSTGRES_BIN=/usr/lib/postgresql/18/bin
export PATH="$GETTOK_POSTGRES_BIN:$PATH"
export RUNNER_TEMP="$native_work/run"
export PNPM_HOME="$native_work/pnpm"
install -d -m 700 "$RUNNER_TEMP" "$PNPM_HOME"
export PATH="$PNPM_HOME:$PATH"
git rev-parse HEAD > "$RUNNER_TEMP/native-gettok-source.txt"
git -C desktop-fixture rev-parse HEAD > "$RUNNER_TEMP/native-desktop-source.txt"
make generate
git diff --exit-code -- backend/ent backend/internal/app/wire_gen.go
```

Build and check each actual owner, including the installed SDK archives:

```bash
(
  cd backend
  go test -c -tags=integration -o "$RUNNER_TEMP/native-financial.test" ./internal/payment/postgres
  go build -tags=integration -o "$RUNNER_TEMP/native-payments-migrate" ./cmd/native-payments-migrate
)
(
  cd integrations/payments-host
  pnpm install --frozen-lockfile
  pnpm audit --prod
  pnpm build
  pnpm foundation:check
  pnpm foundation:assert-dev-only
  pnpm foundation:assert-registry
)
export GETTOK_NATIVE_SERVICE_BINARY="$RUNNER_TEMP/native-financial.test"
(
  cd backend
  tools/native-postgres.sh bash -e -c '
    "$RUNNER_TEMP/native-payments-migrate"
    "$GETTOK_NATIVE_SERVICE_BINARY" -test.v -test.run "^TestNativePayments"
    cd ../integrations/payments-host
    pnpm test
    pnpm test:packed
  '
) 2>&1 | tee "$RUNNER_TEMP/native-payments-qualification.log"
```

Before continuing, run the `Prepare the pinned consumer's test-only denial witness`
step from the [Native subscription qualification workflow](../../.github/workflows/native-subscriptions.yml)
from the repository root. It verifies the two permitted fixture paths and their
clean state, checks and applies the patch from the pinned `desktop-fixture/`,
records its digest, and rebuilds the payments host. This preparation must finish
before compiling the joined fixture; the pinned Desktop consumer requires that
witness.

```bash
(
  cd integrations/native-client
  pnpm install --frozen-lockfile
  pnpm audit --prod
  pnpm sdk:check
  pnpm sdk:pack
  cmp get-tok-native-client-0.1.0.tgz ../../desktop-fixture/vendor/gettok/get-tok-native-client-0.1.0.tgz
  sha256sum get-tok-native-client-0.1.0.tgz > "$RUNNER_TEMP/native-client-source.txt"
)
pnpm --dir frontend install --frozen-lockfile
make build-frontend
pnpm --dir frontend exec playwright install --with-deps chromium
export GETTOK_NATIVE_E2E_BROWSER="$(node --input-type=module -e 'import { chromium } from "./frontend/node_modules/playwright/index.mjs"; process.stdout.write(chromium.executablePath())')"
node frontend/scripts/test-native-checkout-tls.mjs 2>&1 | tee "$RUNNER_TEMP/native-checkout-tls-qualification.log"
(
  cd backend
  bash ../tools/golangci-lint.sh run --build-tags=integration,native_subscriptions,embed ./internal/app
  go test -c -tags=integration,native_subscriptions,embed -o "$RUNNER_TEMP/native-joined.test" ./internal/app
)
(
  cd desktop-fixture
  node scripts/ci/install-dependencies-with-retry.mjs
  pnpm typecheck:workspace
  node --test test/scripts/gettokNativeFailure.test.mts test/scripts/gettokNativeEvidence.test.mts test/scripts/gettokNativeLaunchDiagnostics.test.mts test/scripts/gettokNativeLifecycle.test.mts test/scripts/gettokNativePreparation.test.mts
  pnpm build
  export GETTOK_NATIVE_E2E_PNPM="$(command -v pnpm)"
  test -x "$GETTOK_NATIVE_E2E_PNPM"
  printf '%s' "$GETTOK_NATIVE_E2E_PNPM" > "$RUNNER_TEMP/desktop-pnpm-path"
)
export GETTOK_NATIVE_E2E_PNPM="$(cat "$RUNNER_TEMP/desktop-pnpm-path")"
export GETTOK_NATIVE_E2E_PLAYWRIGHT="$PWD/frontend/node_modules/playwright"
export GETTOK_NATIVE_SUBSCRIPTIONS_E2E=true
export GETTOK_NATIVE_E2E_TMP="$RUNNER_TEMP"
```

Launch the existing parent fixture beneath a fresh display and session bus. The
test itself creates the synthetic buyer, ordinary plan and route, authenticates
the browser, buys through the actual SDK host, then starts the actual Desktop and
OpenCode processes. It never inserts a final paid grant or native receipt.

```bash
(
  cd backend
  xvfb-run -a dbus-run-session -- bash -euo pipefail <<'NATIVE_RUN'
export XDG_RUNTIME_DIR="$RUNNER_TEMP/native-keyring-runtime"
export XDG_DATA_HOME="$RUNNER_TEMP/native-keyring-data"
export XDG_CURRENT_DESKTOP=GNOME
export DESKTOP_SESSION=gnome
install -d -m 700 "$XDG_RUNTIME_DIR" "$XDG_DATA_HOME"
printf '%s' 'synthetic-native-keyring-password' | gnome-keyring-daemon --foreground --unlock --components=secrets --control-directory="$XDG_RUNTIME_DIR/keyring" > "$RUNNER_TEMP/native-keyring.log" 2>&1 &
native_keyring_pid=$!
trap 'kill "$native_keyring_pid" 2>/dev/null || true; wait "$native_keyring_pid" 2>/dev/null || true' EXIT
gdbus wait --session --timeout 20 org.freedesktop.secrets
  tools/native-postgres.sh "$RUNNER_TEMP/native-joined.test" -test.run '^TestNative(InstalledClientGoBoundary|PaymentEvidenceEmbeddedRoutes|SubscriptionFixtureCatalog|JoinedInputObserver|SubscriptionDesktopJourney)$' -test.v -test.timeout 80m
NATIVE_RUN
) 2>&1 | tee "$RUNNER_TEMP/native-joined-qualification.log"
```

Success requires the installed-client `nativeInstalledClientGoBoundary` result,
both embedded payment-route cases, and the parent `nativeSubscriptionJourney: passed` result,
the original purchase/cycle/grant financial assertions, the actual lead and
member launches, mixed-provider and detach evidence, retained bucket replacement,
source filters, genuine secure-storage restart, matching request cancellation,
and the exhausted original paid allowance denying a new upstream request. A
payment-page redirect, individual package pass, or skipped database lane is
insufficient. Keep source SHAs, archive digests, tool versions, every command's
exit status, `native-*-qualification.log`, and the bounded JSON/PNG files under
`$RUNNER_TEMP/gettok-native-desktop-*/evidence/`. Do not publish private browser
inputs, keyring material, credentials, full callback URLs or raw process logs.

Normal child teardown joins Desktop's owned process group, the payment host,
Redis and application workers before storage closes. The PostgreSQL launcher
joins its owned cluster and removes its fresh data directory. The session trap
joins the test keyring; Xvfb and D-Bus then exit. Retain failures for inspection
before deleting anything. Once those processes are stopped and bounded evidence
is saved elsewhere, remove only this procedure's freshly created directory:

```bash
case "$native_work" in
  /tmp/gettok-native-repro.*) rm -rf -- "$native_work" ;;
  *) exit 1 ;;
esac
```

<a id="paddle_sandbox_evaluation"></a>
### Remaining Paddle sandbox qualification

The isolated merchant 47300 evaluation has verified three actual sandbox
payments, native allowance grants, cancellation scheduling, two full refunds,
and recovery after lost responses and database commit failures. See the
[qualification handoff](native_gettok_paddle_handoff.md) for scope and the
[redacted results](../../gettok/validation/paddle-sandbox-qualification.json)
for the final sandbox capture.
Actual monthly renewal and the complete Desktop paid-usage journey remain
**NOT RUN / NOT QUALIFIED**. A separate evaluation requires an authorized
Paddle sandbox merchant and canonical account ID, sandbox API key, immutable
monthly USD price with quantity one and no USD override, an owned test-customer
email, a working sandbox checkout destination, and an HTTPS notification
destination with its endpoint ID and signing secret. The test deployment also
needs isolated native/SDK databases, independent private command and receipt
credentials, and reachable private host/callback origins. No production account
or customer data is an acceptable substitute.

| Checkout profile | Admission | Meaning |
| --- | --- | --- |
| `synthetic_usd_v1` | Sandbox with a native catalog | Existing controlled fixture qualification |
| `paddle_sandbox_evaluation_47300_v1` | Sandbox, application `gettok`, merchant `47300`, with a native catalog | Explicit permission for the bounded external evaluation only |
| `paddle_production_285500_v1` | Production, application `gettok`, merchant `285500`, with a native catalog | Live merchant; see [Live Paddle merchant](native_gettok_paddle_live.md) |
| Other profiles, or any other production checkout | Refused | No admitted collection profile |

Both `enabled` and `checkout_enabled` default to false. Keep
`checkout_enabled:false` until the native deployment configuration and catalog
have been reviewed. The evaluation profile does not establish provider
qualification or production readiness. Catalog loading, immutable purchase terms
and exact paid-evidence validation remain authoritative. Disabling checkout leaves
enabled evidence custody and recovery available, including production custody.

The owner-approved evaluation uses product `pro_01m95qprnytdqadecnwxp1q3t5`,
price `pri_01m95qv6h547q1vs490m27b65x`, USD 20 per month inclusive, quantity one,
no trial or discount, and USD 20 native test allowance with no automatic wallet
overage. Bind those terms in the reviewed native catalog and matching host offer;
the profile name alone does not validate the catalog or provider evidence.

| Offer version | Request terms | Status |
| --- | --- | --- |
| 1 | `gpt-4o-mini`, 65,536 input bytes, 1,024 output tokens, USD 0.10 per request | Replaced by version 2 in both catalogs; existing purchases keep these saved terms and refuse every Desktop OpenCode request |
| 2 | `gpt-4o-mini`, 262,144 input bytes, 16,384 output tokens, four outstanding admissions, USD 0.10 per request | Reviewed example for new purchases |

Desktop OpenCode requested up to 149,812 bytes and sent output caps of 8,192
and 32,000 tokens in the joined journey. Admission refuses a larger cap instead
of lowering it. Version 2 admits any cap up to 16,384, the `gpt-4o-mini` output
limit in the model catalog. A purchased maximum above the model limit would sell
requests the upstream rejects, or that a provider rule strips and dispatch then
refuses. Requests with the 32,000 cap therefore stay refused on `gpt-4o-mini`
until Desktop sends at most 16,384 for that model, for example by declaring the
model output limit in its GetTok provider configuration. A model with a larger
output limit, such as `gpt-4.1-nano` (32,768), would need its own reviewed
revision and tariff.

With checkout enabled, startup checks every purchasable offer against the loaded
model catalog. It refuses to start when an offer's `maxOutputTokens` exceeds a
model's output limit or a model has no known limit. Disabled checkout skips the
check, so retained purchases and evidence custody do not depend on it.

The [example catalog](../../deploy/native-payments/paddle-sandbox-47300-v2.catalog.example.json)
and [host offers](../../deploy/native-payments/paddle-sandbox-47300-v2.host-offers.example.json)
use placeholder plan and group IDs; replace them with the deployment's records.

A monthly offer may carry `planRank`, the plan order the Payments SDK uses for
[plan changes](native_gettok_plan_changes.md); a higher rank costs more and
plans at the same price share a rank. The native catalog's `offer` and the host
`offers` must carry the same rank or none. The host compares the complete
snapshot, so a rank in only one of them refuses every fresh checkout of that
offer with `catalog_mismatch`. Adding a rank to an existing offer needs no new
version and no data migration: orders keep the snapshot saved without a rank,
and the SDK reads ranks from the current catalog by offer ID. Change both files
with checkout disabled, as below. After that, do not renumber or reorder ranks
in place; the SDK 0.8 migration guide explains why. A rank outside 0 to 2^53-1
stops both services at startup.

Both the native catalog and the host `offers` list hold one revision per offer
ID, and each refuses a repeated ID at startup. Version 2 therefore replaces
version 1 instead of being added beside it:

1. Keep `checkout_enabled:false` while the deployment changes.
2. Replace the version 1 entry with the version 2 entry in the native catalog
   and in the host `offers`, with the same offer ID, plan and provider price.
3. Restart the host and the native service, then enable checkout again.

Existing purchases do not read today's catalog. Each order keeps the offer and
terms snapshot saved when it was prepared. A retried purchase request repeats
the original SDK intent with that saved offer, and the host resolves a retained
request from its intent rather than from the catalog. Paid evidence, renewals,
the current subscription view and cancellation keep using the saved version 1
terms. `TestNativePaymentsOfferReplacementKeepsSavedTerms` follows these steps
in PostgreSQL, and the installed service qualification reopens the host with
only version 2 and replays a retained intent without another provider mutation.

There is no automatic move from version 1 to version 2. A version 1 subscriber
keeps version 1 terms on every renewal. A new purchase is refused while the
payer has a live purchase or an unexpired paid period. To move, the subscriber
cancels at period end, and buys version 2 after the paid period ends; the
cancellation grants and refunds nothing.

The version 2 ceiling assumes a qualified fixed tariff of USD 0.15 input, 0.075
cache read and 0.60 output per million tokens, giving a worst case of USD 0.0492
per request: 262,144 input tokens and 16,384 output tokens. It also assumes
`groupRates` `{"1": 1}`, a group multiplier of one, so the allowance is charged
at the upstream tariff with no markup. With a USD 20 price and a USD 20
allowance, a payer who uses the whole allowance costs as much as the price, so
payment fees and taxes make that period a loss; only unused allowance leaves a
margin. A deployment that needs a margin must set a larger group rate or a
smaller allowance in a reviewed revision. The embedded commercial catalog
entry for `gpt-4o-mini` carries a priority service-tier multiplier, so the
exposure guard refuses it. The qualified route must supply a fixed tariff without
service-tier prices.

Do not label external evaluation as synthetic. Public SDK host evaluation can
establish a narrower provider boundary, but cannot qualify joined native checkout.
The loopback-only joined fixture above must not receive external credentials.

Paddle documents separate sandbox credentials, catalog and test cards in its
[sandbox guide](https://developer.paddle.com/sdks/sandbox/). Its
[webhook simulator](https://developer.paddle.com/webhooks/simulator/) sends events
without executing transactions; record simulator evidence separately from an
actual sandbox checkout or recurring collection.

1. Pin the tested Desktop/GetTok revisions and SDK archive digests. Apply the
   complete native migrations and `pnpm migrate` in `integrations/payments-host`
   using its separate migration role. Start only the isolated test deployment.
2. Match `native_payments.application_id`, `payment_account_id`, `environment`
   and `producer_namespace` to the host's `scope` and `producerNamespace`.
   Keep the environment `sandbox`. Match the native catalog's original offer
   version, policy, amount, benefit slot and provider price to the host's immutable
   `offers`. Review the evaluation profile against these exact inputs before
   enabling test checkout; do not edit saved purchase terms to repair a mismatch.
3. Set `GETTOK_PAYMENTS_CONFIG` to the host JSON, the normal and migration database
   URLs to separate test roles, and the four secret references described in the
   [host lifecycle](../../integrations/payments-host/README.md#deployment-and-lifecycle).
   Native `host_url` reaches the private host; host `callbackUrl` reaches the
   exact `/internal/payments/evidence` handler. The external Paddle destination
   ends at host `/webhooks/paddle`. Keep command and callback bearers distinct,
   verify unauthorized callbacks are rejected, and use this destination's secret.
4. Register the SDK-required transaction, subscription and adjustment event types
   for that destination. Record the exact configured event set and API version
   against the pinned SDK adapter. After the reviewed evaluation configuration is
   ready, set `GETTOK_PAYMENTS_ENABLE=true` and start the host with `pnpm start`. Authenticate
   the synthetic buyer in GetTok, and create one purchase through the existing
   subscription page. Complete provider checkout with a documented sandbox test
   card. Retain redacted provider transaction/subscription/notification IDs.
5. Verify SDK intake custody, original intent/request-key correlation, delivery
   identity and native receipt ACK. Require one native purchase, paid cycle and
   grant with the exact provider period, buyer, pre-tax price and saved offer.
   A checkout return or HTTP 200 alone is not the acceptance condition. Redeliver
   the same notification and lose one consumer ACK; the original effect must
   remain single. Restart both owners and confirm pending work resumes.
6. Exercise actual sandbox renewal and failed collection under the provider's
   supported test lifecycle. Require a paid successor's exact bounds and no
   allowance from pending/failed collection. Confirm period-end cancellation
   through GetTok's management action and payment-method update through the
   SDK-owned link. Test documented adverse notifications against the original
   cycle and verify a later paid grant is preserved. If only simulator events
   are available for a case, mark actual recurring/adverse execution **NOT RUN**.
7. Reconcile a deliberately missing notification through the host's public SDK
   recovery owner, preserving original namespace and operation IDs. Export exact
   observed results and unresolved gaps. Stop new checkout and fence affected
   inference through the existing deployment ingress/admission control. Cancel
   only this test subscription through its existing owner and drain retained work
   before revoking test credentials and removing the test deployment. Keep native
   authority and payment evidence/recovery enabled during the drain. Do not delete
   receipts or issue another charge to resolve an unknown result.

### Remaining DeepInfra route qualification

This boundary is **NOT RUN / NOT QUALIFIED**. Required inputs are an authorized
test-only provider credential, exact model/version and GetTok group mapping,
fixed input/output/cache tariffs, a permitted test-spend ceiling and a numerical
exposure profile approved for the test. Provider billing observations must be
available for comparison. The synthetic `gpt-5.1` route is not a claim that this
model name or its fixture prices identify any DeepInfra product.

1. Record the actual model's current API and pricing specification. DeepInfra's
   [Chat Completions](https://docs.deepinfra.com/chat/overview),
   [streaming](https://docs.deepinfra.com/chat/streaming) and
   [tool-calling](https://docs.deepinfra.com/chat/tool-calling) contracts describe
   the transport; they do not establish this implementation's cost envelope for
   an arbitrary model. Keep the selected profile to text, client-side function
   tools, one answer, one physical upstream attempt and the qualified flat tariff.
2. Before enabling that test route, establish conservative input-token bounds
   including tool schemas/framing, total billable output/reasoning bounds and
   every applicable cache price. Calculate a per-request ceiling and payer-wide
   outstanding-admission envelope within the authorized test budget. If those
   bounds cannot be established, keep the route unsupported and record the
   smallest required owner correction; a few low-cost responses are not proof.
3. Configure only the isolated provider/group through the existing GetTok owner,
   using the exact upstream model mapping and protocol. Keep its test credential
   in server-side provider storage. Use the synthetic payment mechanism for a
   fresh purchase whose immutable catalog already contains that exact qualified
   model, group, limits and rates. Then obtain Desktop lead/member managed keys
   through native browser authorization and select that exact supported model.
   Do not reuse or rewrite the joined fixture's original grant. This needs a
   separate explicitly authorized deployment, not a secret override to the joined
   fixture, a live payment or a direct paid-grant insertion.
4. Execute bounded text streaming and an actual local read-tool round trip for
   both lead and teammate. Record upstream request identity, model, token counts,
   completion status and provider cost without prompts or credentials. Compare
   measured native actual/customer/operator totals and Usage with the provider's
   observations. Verify no alternate model, route, retry or provider-billed tool
   was introduced by the runtime.
5. Exercise cancellation and a near-limit concurrent case within the approved
   spend budget. Retain uncertain accepted work; require no wallet debit or new
   payment intent, original-period settlement and denial of further admission
   after exhaustion. Restart the ordinary owners and verify history and recovery.
   A missing final usage observation remains incomplete, never zero. Keep tariffs
   fixed until all accepted work has drained before evaluating another profile.
6. Fence admission, drain/reconcile accepted work, detach/disconnect the managed
   recipients and revoke only the test provider credential. Retain exact source,
   profile, provider observations and pass/fail/unsupported outcomes. Production
   route enablement remains a separate decision outside this task.


<a id="manual_one_time_sandbox"></a>
## Manual one-time sandbox qualification

The manual profile reuses native purchases, receipts, paid cycles and grants. It
accepts a fixed USD quote and authenticated collection evidence in sandbox, and
in production only under the closed
[NOWPayments production profile](#nowpayments_production).
The first retained qualifying receipt anchors one UTC calendar month; later
revisions reuse that interval. No external subscription reference is synthesized.
The original payer lock and unique native purchase slot apply across collection
methods. An extra transaction for an already fulfilled manual purchase is held.
Any held receipt for that purchase, including a duplicate or late payment, keeps
the slot occupied for reconciliation. Only after the completed period expires and
all its evidence is unheld can the next purchase retire the slot under the same
payer lock.

The first-receipt month anchor is a synthetic fixture rule, not an approved
production paid-time policy. Before external qualification or activation, the
owner must decide whether the commercial period uses a provider-authoritative
paid timestamp or the persisted first-accepted receipt time. Provider
`updated_at` is not treated as proof of paid time.

The NOWPayments provider comes from the same pinned SDK source as Paddle;
[the host artifact manifest](../../integrations/payments-host/vendor/source.json)
records its unpublished candidate revision and archive hashes. Its package remains private. The
synthetic installed-service E2E uses `ManualScopeOptions` and intercepted sandbox
HTTP to verify the fixed USD quote, USDT TRC20 transfer instructions, signed IPN,
independent authenticated payment read, SDK PostgreSQL custody, native receipt,
lost-ACK retry and one paid cycle. Two more runs send keyless adverse evidence
through the same path: an expiry with nothing received releases the purchase and
a later deposit stays held, and a short payment holds the purchase.

When the native manual scope is enabled, GetTok registers the separate
`/internal/payments/evidence/nowpayments` callback with its own secret and
receiver, and a lifecycle worker asks the host every 30 seconds to re-read recent
waiting one-time purchases through `/v1/purchases/refresh`. The normal
`integrations/payments-host/src/main.ts` entrypoint composes the NOWPayments
sandbox provider when its configuration has a `manual` block. Keep manual
checkout disabled outside a reviewed sandbox evaluation.

| Refresh worker | Behavior |
| --- | --- |
| Order | A per-scope cursor walks waiting purchases from the last two days in ID order, so abandoned checkouts cannot starve a newer paid purchase |
| Backoff | Each purchase waits 30 seconds after its first read, then twice as long after every read, up to 30 minutes |
| Budget | At most 20 reads per scope and pass; each read waits up to 20 seconds, above the host's 15 second provider timeout; a pass stops before a read it cannot finish within 60 seconds |
| Logs | `native payment refresh pass failed` with counts and `failed_passes`, then up to five `native payment refresh failed` lines with `purchase_id`, `stage` and `error_kind`; no error text, provider body or credential |

The cursor and backoff live in memory. A restart reads every waiting purchase
once more, which is harmless because a read never grants by itself.

`native_payments.manual.simulated_sandbox_collection` must be `true` before a
receipt with a `nowpayments-direct-sandbox-simulated` profile can grant. The
setting is valid only with `nowpayments_sandbox_evaluation_v1`, and the store
refuses it for any other provider, environment or transfer policy. Without it,
such a receipt is held as `simulated_collection_disabled`, even when the payment
host's own `simulatedSandboxCollection` is on. Every simulated grant logs
`native payment granted a sandbox-simulated collection` with the purchase,
transaction and message identities.

Two opt-in live tests in `service.integration.test.ts`
(`GETTOK_NOWPAYMENTS_SANDBOX_LIVE=true` with a sandbox API key, IPN secret and a
public HTTPS relay) passed on 11 December 2026 against the real NOWPayments
sandbox: a genuine signed IPN reached one native paid cycle, and with every IPN
dropped the refresh route recovered the same single paid cycle. The sandbox
reports zero collected value for its simulated payments, so these runs use the
sandbox-only `simulatedSandboxCollection` setting. Production qualification is
**NOT QUALIFIED**: no real production payment has been observed yet.

### Paying the next period in advance

A one-time period does not renew by itself. During the last seven days of a
running one-time period (`NativeManualRenewalWindow`), the purchase panel shows
when the next period can be paid and offers the one-time offer again. The
payer can then start one more one-time purchase in the same scope, and that
purchase records the running one in `renews_purchase_id` (migration 336). When
its payment is accepted while the running period still lasts, the new period
starts exactly where the running one ends, so paying early neither shortens it
nor leaves a gap. Calendar months count from the first period of an unbroken
chain, so a chain that starts on January 31 runs to February 28 and then
March 31 instead of drifting to the 28th. Paid after the running period ended,
it starts at the accepted receipt time as before.

The renewal stays closed while any of the following is true:

- the running period has a refund hold or a held receipt, including keyless
  adverse evidence for its paid transaction. A keyless receipt held as
  `purchase_correlation_unavailable` does not count once the purchase's own
  receipt for the same transaction is applied. That reason only marks evidence
  with neither a paid fact nor an adverse one, such as the read of a waiting
  payment that NOWPayments reports right after checkout. A paid fact without a
  key is held as `uncorrelated_paid_evidence` and keeps the renewal closed;
- another purchase of the payer is live, such as an advance purchase already
  waiting for the running one, or an earlier purchase that a refund hold keeps
  active after its period ended;
- another paid grant of the payer has not expired yet. A paid advance period
  therefore offers its own renewal only after the period before it ends.

The purchase panel and the purchase request check the same rule, so the panel
does not offer a renewal that the request would refuse.

Until the advance purchase is paid, the purchase view keeps showing the running
period and attaches the advance purchase as `renewal`, with its transfer request
or review state. An advance purchase that expires with nothing received is
released automatically, and a stuck one can be released with
[`native-payments-release`](../../backend/cmd/native-payments-release/README.md);
either way the renewal reopens, and once the running period ends the payer can
buy again. A late deposit for an abandoned advance purchase is held and never
granted.

Known limitation: the renewal rule is checked when the advance purchase is
bought, not when it is paid. If the running period gets a refund hold after
that (for example its payment is disputed) and the advance purchase is paid
anyway, the new period still starts where the held period would have ended.
The payer has no usable paid access between the hold and that start, at most
the seven-day renewal window. Look at such a payer together with the hold; the
held receipts query below lists the running period's payment.

GetTok's existing 7, 3 and 1 day expiry emails are the renewal reminders. Once
the next period is paid in advance, the running period gets no expiry email,
because another usable grant of the same plan continues it. That rule covers
every grant, ordinary subscriptions included; see
[expiry reminders](../domains/payments_and_entitlements.md#subscription_expiry_reminders).

<a id="native_collection_policy"></a>
### Collection policy

One fixed-quote crypto period follows the usual crypto checkout rules. The
payment host applies the defaults below when its `manual` block leaves a field
out; an explicit value wins.

| Question | GetTok rule | NOWPayments basis |
| --- | --- | --- |
| Who pays the fees | The buyer. `feePaidByUser` defaults to `true`, so `pay_amount` includes the NOWPayments service fee and estimated network fee, and the merchant receives about the USD tariff | `is_fee_paid_by_user`: "Required for fixed-rate exchanges with all fees paid by users" |
| Exchange rate | Always fixed (`is_fixed_rate`). An unpaid payment expires after a time NOWPayments sets: its documentation names 10 minutes for the frozen rate, sandbox payments on 12 December 2026 expired about 20 minutes after creation, and production is not verified. The purchase is released only while the unfunded mark remains in place; if a later revision withdraws it, an operator must review and release the held purchase before another quote. The panel asks the buyer to pay at once, in one transfer, within about 10 minutes | API reference: "the rate of exchange will be frozen for 10 minutes. If there are no incoming payments during this period, the payment status changes to "expired""; [fixed-rate article](https://nowpayments.io/blog/fixed-rate): "It's important to note that the rate freezing period is 10 minutes." |
| Shortfall tolerance | Up to 1% of the quoted crypto amount (`underpaymentToleranceBps` 100, at most 500) still pays the quote, flagged for review | The dashboard Payment cover example: a 1% cover accepts a payment where the buyer "forgets to include the network fee" |
| Overpayment | One paid period; the surplus never becomes quota or balance and is refunded on request | No automatic credit exists |
| Shortfall beyond the tolerance | No paid period and no top-up window; the purchase is held for an operator | `partially_paid` "Appears when the funds have arrived in your wallet"; a later deposit to the same address is a separate re-deposit, and NOWPayments does "not recommend configuring your system to automatically provide services" from it |
| Payer slot | Reserved while the quote can still be paid. Released automatically only when the provider expires the payment with nothing received; otherwise an operator releases it after settling the funds | `failed` does not say whether funds arrived, and `refunded` follows a refund the operator already handles |

Sources: the NOWPayments [API reference](https://documenter.getpostman.com/view/7907941/2s93JusNJt)
(create payment, payment statuses, "Repeated Deposits and Wrong-Asset Deposits")
and the [Payment cover](https://nowpayments.io/blog/nowpayments-tech-update)
announcement. The SDK's own tolerance default stays exact; 1% is GetTok's
choice because the buyer already pays the estimated network fee and the
remaining gap is rounding or a wallet fee.

The sandbox does send an IPN when a payment expires. On 12 December 2026 two
sandbox payments each got an `expired` notification about 20 minutes after they
were created, and the one with a GetTok purchase released it. Production delivery
of that IPN is not verified. Deposits can still arrive after expiry, nothing
shows that NOWPayments notifies about them, and GetTok's refresh re-reads only
waiting purchases. Such a deposit may therefore never reach GetTok, and the held
receipts query below cannot show it. Review expired payments with funds,
re-deposits and wrong-asset deposits in the NOWPayments dashboard as well, and
keep its repeated and wrong-asset deposit statuses at Partially paid.

### Paid value and review

The real authenticated payment read has no `actually_paid_at_fiat`, and the IPN
reports it as 0, so the SDK proves the fixed USD quote from the fixed-rate
payment itself: the read must report the quoted `price_amount` in USD,
`usdttrc20`, the same order and payment, and `actually_paid` of at least
`pay_amount` less the host's `underpaymentToleranceBps` (see
[Collection policy](#native_collection_policy)).

| Collection | GetTok outcome | Operator signal | Operator action |
| --- | --- | --- | --- |
| Exactly the quoted crypto amount | One paid period | None | None |
| More than the quote | One paid period, surplus not credited; receipt reason `collection_overpaid` | `native payment granted a collection that needs review`, `review=overpaid` | Refund the surplus from the NOWPayments dashboard when the payer asks |
| Short, inside the tolerance | One paid period; receipt reason `collection_underpaid_tolerated` | Same line, `review=underpaid_tolerated` | Accept the shortfall or follow up |
| Expired with nothing received | Receipt held as `adverse_unfunded`; the purchase moves to `expired` and the payer can buy again; `payment_audit_logs` gets `NATIVE_PURCHASE_EXPIRED_UNPAID` | `native one-time purchase expired without payment` | None |
| Expired with nothing credited, but the authenticated read names an incoming transaction (`payin_hash`) | Receipt held as `adverse_evidence`; the purchase moves to `held` instead of `expired` | `native purchase held for operator review` | Check the transaction in the NOWPayments dashboard; refund or credit it, or release the purchase if nothing arrived. The IPN carries no `payin_hash`, so a signed `expired` IPN that arrives before any read still releases the purchase, but a later read is conditional: expiry does not trigger a read and refresh excludes expired purchases. Only an in-flight read or another notification may reveal a late deposit; otherwise reconcile in the provider dashboard |
| Expired with nothing received, but GetTok gets a later revision of the payment first: any later read or notification, such as GetTok's own refresh, withdraws the SDK's unfunded mark for good | Receipt held as `adverse_evidence`; the purchase moves to `held`, and the marked expiry, if it still arrives, no longer releases it | `native purchase held for operator review` | Check the payment in the NOWPayments dashboard; if nothing arrived, release the purchase |
| Short beyond the tolerance, failed, refunded, or expired after an earlier held receipt of the purchase showed funds (whatever it was held for) | Receipt held as `adverse_evidence` (`adverse_unfunded` for the expiry); the purchase moves to `held` | `native purchase held for operator review` | Settle the funds outside GetTok, then release the purchase |
| Late deposit to an expired or released purchase, a paid transaction the checkout did not name, or any other held paid fact | Receipt held (for example `adverse_evidence`, `late_one_time_payment` or `checkout_transaction_mismatch`); the purchase keeps its state and nothing is granted | `native payment held for review with possibly collected funds` | Refund or credit the deposit outside GetTok |
| Evidence for a payment no checkout named | Receipt held; no purchase changes | `native payment evidence held without a matching purchase` | Look the payment up in the NOWPayments dashboard |
| Sandbox simulation (zero paid) | One paid period only with `simulated_sandbox_collection`; receipt reason `collection_simulated` | `native payment granted a sandbox-simulated collection` | Sandbox only |

Adverse evidence without a completion, such as an expired or short payment,
reaches GetTok without a purchase key. The provider transaction the checkout
named (`checkout_transaction_ref`, migration 335) is how it finds the purchase.
That link can only hold or release the purchase; a grant still needs the
purchase key and a qualifying completion. Evidence can arrive before the
checkout saved its transaction, for example when the start response was lost
and the quote expired before the payer recovered the purchase. It is held
without a purchase at first, and saving the checkout applies it with the same
rules, so the recovered purchase is released or held instead of showing the
expired quote. Once the checkout saved its transaction, a paid fact for a
different transaction never grants the one-time purchase, even with its key.

A held or expired one-time purchase no longer shows its transfer request,
leaves the refresh queue, and cannot be granted by a later clean read or a late
deposit to the old address. A held purchase still reserves the payer slot until
an operator settles the funds and releases it with
[`native-payments-release`](../../backend/cmd/native-payments-release/README.md),
which records the operator and reason in `payment_audit_logs`
(`NATIVE_PURCHASE_RELEASED`). Find held one-time purchases with a read-only
query:

```sql
SELECT p.id
FROM gettok_native_purchases p
JOIN gettok_native_payment_receipts r ON r.financial_scope = p.financial_scope
 AND r.aggregate_type = 'transaction'
 AND (p.request_key = r.purchase_key OR p.checkout_transaction_ref = r.aggregate_id)
WHERE p.state = 'held' AND p.offer->>'profile' = 'one_time' AND r.disposition = 'held' AND p.user_id = $1
GROUP BY p.id;
```

Drop the `p.user_id` condition to list every payer; `r.reason` and
`r.aggregate_id` give the reason and the provider transaction.

That query only finds purchases that are still `held`. A deposit that arrives
after the purchase expired or was released leaves the purchase as it is, so
review every held payment receipt as well, together with the NOWPayments
dashboard check in [Collection policy](#native_collection_policy) for deposits
the provider never reported. Receipts for an expiry with nothing
received (`adverse_unfunded`) and recurring renewals that wait for their first
cycle (`awaiting_initial_cycle`) need no action. Neither do keyless reads held
as `purchase_correlation_unavailable` for a payment whose purchase receipt was
applied: they carry neither a paid fact nor an adverse one, like the read of a
waiting payment right after checkout. A keyless read of a payment that was
never applied stays listed, because it may be the only trace of funds, and so
does a paid fact without a key (`uncorrelated_paid_evidence`). Plan change holds
`plan_change_unconfirmed`, `plan_change_pending_mismatch`,
`plan_change_awaiting_source` and `plan_change_credit_awaiting_upgrade` are
listed too: they usually resolve on their own when the next receipt of the
purchase replays them, so look at one only when it stays held after the
lifecycle observation or upgrade charge it waits for
([Native plan changes](native_gettok_plan_changes.md#native_plan_change_renewal)).
A proration credit waits as `plan_change_credit_awaiting_upgrade` for at most 72
hours from its first receipt; then a worker that runs every five minutes, with
`plan_changes` on or off, holds it as adverse, so one that stays listed longer
means that worker is not running or its replay fails (warning
`native plan change credit sweep failed`)
([early credit](native_gettok_plan_changes.md#native_plan_change_credit)):

```sql
SELECT r.aggregate_id AS transaction_ref, r.reason, p.id AS purchase_id, p.state, r.created_at
FROM gettok_native_payment_receipts r
LEFT JOIN gettok_native_purchases p ON p.financial_scope = r.financial_scope
 AND (p.request_key = r.purchase_key OR p.checkout_transaction_ref = r.aggregate_id)
WHERE r.disposition = 'held' AND r.aggregate_type = 'transaction'
  AND r.reason NOT IN ('adverse_unfunded', 'awaiting_initial_cycle')
  AND NOT (r.reason = 'purchase_correlation_unavailable' AND r.purchase_key = '' AND EXISTS (
    SELECT 1 FROM gettok_native_payment_receipts a
    WHERE a.financial_scope = r.financial_scope AND a.aggregate_type = 'transaction'
      AND a.aggregate_id = r.aggregate_id AND a.disposition = 'applied'))
ORDER BY r.created_at DESC;
```

Granted
collections that need a look carry a receipt reason starting with
`collection_`:

```sql
SELECT r.reason
FROM gettok_native_payment_receipts r
JOIN gettok_native_paid_cycles c ON c.financial_scope = r.financial_scope AND c.transaction_ref = r.aggregate_id
WHERE r.disposition = 'applied' AND r.reason LIKE 'collection_%' AND c.purchase_id = $1;
```

| Manual profile | Retained transfer destination | Meaning |
| --- | --- | --- |
| `synthetic_crypto_usd_v1` | Only `synthetic...` fixture addresses | Controlled fixture qualification |
| `nowpayments_sandbox_evaluation_v1` | A provider-issued TRON address with a valid Base58Check checksum | Bounded NOWPayments sandbox evaluation; requires the payment host to compose the sandbox provider |
| `nowpayments_production_v1` | A provider-issued TRON address with a valid Base58Check checksum, production store only | Real USDT TRC20 payments; closed, see [NOWPayments production profile](#nowpayments_production) |

The first two profiles are sandbox only and the purchase page labels the
instruction as a test that must not receive real funds. The evaluation profile
does not qualify the provider or permit production checkout.

<a id="nowpayments_production"></a>
## NOWPayments production profile

Status on 13 December 2026: `nowpayments_production_v1` is prepared and closed.
GetTok admits closed custody but refuses open checkout. The payment host refuses
the production scope, and no real payment has been made. The pinned SDK revision already has a
separate production factory, but it is unqualified and the host does not compose
it.

| Layer | Behavior |
| --- | --- |
| GetTok configuration | `native_payments.manual` with this profile is a production NOWPayments scope. It needs enabled recurring custody in `production` (the live Paddle block), its own `payment_account_id`, producer namespace and both secrets. GetTok rejects `checkout_enabled: true` until production qualification and integration; the example keeps the switch off |
| Sandbox separation | The synthetic and sandbox evaluation profiles cannot sit next to production custody, this profile cannot sit next to sandbox custody, and `simulated_sandbox_collection` is refused |
| Custody | Only this profile's store uses the `production_tron` transfer policy: a provider-issued TRON address with a valid checksum, USDT TRC20 only. A sandbox-simulated receipt is held as `simulated_collection_disabled` |
| Payment host | Checks a production `manual` block like a sandbox one, then `serve` and `migrate` stop with `Production NOWPayments is not available: the Payments SDK has no qualified production NOWPayments provider yet`. The sandbox provider refuses a production scope too |
| Purchase panel | A purchase issued in production shows the transfer without the sandbox warning, names USDT on TRON (TRC20) as the only accepted asset and keeps the single-transfer rule with its approximate 10-minute window. Production one-time offers read "Pay with crypto" |

| File | Use |
| --- | --- |
| [GetTok config block](../../deploy/native-payments/nowpayments-production-v1.gettok-config.example.yaml) | Production `native_payments` block; the recurring keys repeat the live Paddle block and the `manual` block is what this profile adds |
| [Native catalog](../../deploy/native-payments/nowpayments-production-v1.catalog.example.json) | Copy to `/app/data/native-payments/nowpayments-production-v1.catalog.json` once the plan terms are filled in |
| [Host manual block](../../deploy/native-payments/nowpayments-production-v1.host-manual.example.json) | The `manual` value of the production payment host configuration |

The examples offer the five live plan prices (6, 16, 50, 100 and 200 USD) as
one-month crypto quotes. That pairing is a placeholder for the owner's price
decision. Plan terms stay empty, so GetTok refuses to start with the unfilled
catalog. `nowpayments-production` is GetTok's name for the one NOWPayments
production account, not a dashboard value; keep it fixed, because it is part of
every receipt's financial scope.

Leave `GETTOK_NATIVE_MANUAL_CHECKOUT_ENABLED` unset until the qualified host and
GetTok release in step 7 are installed. The current GetTok rejects an open switch
during configuration validation, before admitting a purchase.

Owner steps, in order:

1. **Account.** Open or verify the production NOWPayments account that will
   collect GetTok payments.
2. **Payout wallet.** Add the USDT TRC20 wallet that receives the funds. The
   NOWPayments help page places it under Store Settings, Outcome Wallet.
3. **API key and IPN secret.** NOWPayments help pages place both in Store
   Settings ("Add new key", then the Instant Payment Notifications section);
   other current guides name the path Settings -> Payments -> API keys and
   Settings -> Payments -> Instant payment notifications. Check the path in the
   live dashboard. The IPN secret is shown only once. Store the values as
   `GETTOK_PAYMENTS_NOWPAYMENTS_API_KEY` and
   `GETTOK_PAYMENTS_NOWPAYMENTS_IPN_SECRET` for the payment host only, together
   with new `GETTOK_PAYMENTS_MANUAL_SERVICE_SECRET` and
   `GETTOK_PAYMENTS_MANUAL_CALLBACK_SECRET` for both GetTok and the host.
4. **Dashboard collection settings.** Apply [Collection policy](#native_collection_policy):
   repeated and wrong-asset deposits stay at Partially paid.
5. **Public webhook.** NOWPayments must reach the payment host over public
   HTTPS: route `https://gettok.org/webhooks/nowpayments` to the host's
   `/webhooks/nowpayments`. The reverse proxy for this route is prepared in
   platform-infra PR #526. Both SDK merchant factories send `ipnCallbackUrl` as
   `ipn_callback_url` with every payment they create.
6. **Commercial decisions.** Fill in the catalog and host offers: prices, plan
   terms and allowance. Decide the paid-time rule from
   [Manual one-time sandbox qualification](#manual_one_time_sandbox): the first
   accepted receipt or a provider paid time. The current one-time cycle uses the later of the retained receipt time and the previous period end, or reuses an existing paid-cycle start. Implement and qualify the selected rule before enabling checkout; selecting provider paid time requires a code change and a qualified release.
7. **Production factory qualification.** The pinned SDK revision already has
   `createNowPaymentsProductionProvider`, a separate factory fixed to
   `https://api.nowpayments.io/v1` that refuses a sandbox scope, any
   `simulatedSandboxCollection` value and an injected transport. It is not
   qualified: one small real payment, made by the Payments SDK qualification
   against the production API outside GetTok, has to confirm the paid-value
   rule. The vendored SDK README says the rule "is only observed against the
   sandbox; production stays unqualified until a real payment confirms it and
   the owner enables the production profile". After that GetTok moves to the SDK
   release that carries the factory, composes it in the payment host with the
   production secrets, and replaces the host refusal, the sandbox-only
   namespace check and the GetTok checkout refusal together.
8. **Enable decision.** Before enabling checkout, verify the selected paid-time rule is implemented and qualified. Before rolling back a Paddle-capable host, stop new plan changes and retain candidate reconciliation until all dispatched operations settle or are explicitly reconciled; the NOWPayments switch does not close Paddle upgrades. With the host running, set
   `GETTOK_NATIVE_MANUAL_CHECKOUT_ENABLED=true` and recreate the GetTok
   container. Pay once on the smallest plan and check one paid cycle and grant
   with the exact period. To close checkout again, remove the variable and
   recreate the container; evidence custody and recovery keep running.

Sources for steps 2 and 3: NOWPayments
[How to set up an account](https://nowpayments.io/help/about-nowpayments/how-to-start/how-to-set-up-an-account)
and [What is IPN](https://nowpayments.io/help/what-is/what-is-ipn), read on
12 December 2026.

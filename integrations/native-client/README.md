# Native GetTok client

This private Service-profile package is owned and released with GetTok. Desktop
main consumes the packed archive; browser and renderer code never receive its
application tokens or managed inference credentials. The ordinary export has no
runtime dependency on Foundation, a generator, or a Node framework.

`openapi.json` is the REST wire contract. `sdk:generate` runs pinned
openapi-typescript into `src/generated`, a generated-only leaf. The owner facade
adds same-origin navigation, bounded reads, deadlines, response validation and
explicit mutation identity. Desktop owns secure storage, refresh serialization,
account changes and publication of results. No mutation is retried implicitly.

## Development

Use Node 26.12.1 and pnpm 11.28.10 with the frozen lock. TypeScript 7.0.2 compiles
the facade. The generator's TypeScript 5.9.3 compiler API is separately pinned
through its scoped override because openapi-typescript 7.13.0 requires that API;
it does not replace the facade compiler or enter the packed runtime.

```sh
pnpm install --frozen-lockfile --ignore-scripts
pnpm sdk:generate
pnpm sdk:check
pnpm sdk:pack
```

The check regenerates separately, compares complete output using the public
Foundation 4.2.2 development API, compiles the package and installs a real archive
in a separate consumer before its service transport tests. Native PostgreSQL and
browser-flow tests live with GetTok's actual owning service.

The qualified launch tuple is OpenCode / OpenAI chat. All endpoint and model
selection comes from GetTok's native catalog; unsupported tuples are unavailable.
A binding identifies one credential permanently. Replacement uses a new binding;
verified paid-period successor handoff may update its subscription pointer.
Historical usage must pass the persisted key ID as `dates.keyId`, including
history after a fresh same-account/same-installation authorization.

A lost refresh response requires fresh browser authorization. A lost revoke
response is safely repeated using the retained token only for that withdrawal;
ordinary resource reads continue to reject a revoked grant. An unsuccessful
analytics response remains an error and never becomes a zero-usage bucket.

Fresh approval for the exact same account, installation and fixed client reuses
the compatible unrevoked grant ID. The database permits only one active grant
for that tuple. If approval returns a different grant ID, the previous grant is
already durably revoked and all its managed credentials fail admission, even
when physical key deletion remains pending. Desktop can use this owner receipt
to resolve an earlier uncertain withdrawal after local credential persistence
failed; a different account provides no evidence about the previous grant. A
reused grant can be withdrawn explicitly with its newly issued credential.

Configured central Identity retains its existing assurance policy. Approval and
recipient creation or replay require sensitive continuity. Native authority
retains only the exact server-owned central session reference; fresh status is
checked through Identity, and neither native refresh nor replay extends the
original proof. Current ordinary-only central profiles continue to refuse
sensitive operations until their owner qualifies a continuity policy. Qualified
policies use this same native path without a central-account exclusion or a
local-login fallback. Financial admission rechecks the original central session,
terminal closure and lifecycle floors in its SQL transaction, with central locks
preceding the payer lock and no remote I/O.

## Native server lifecycle and restore

The optional server profile uses existing GetTok configuration:

```yaml
native_client:
  enabled: true
  origin: http://127.0.0.1:51281
  authority_epoch: synthetic-test-authority-generation-0001
```

The origin is canonical and has no trailing slash. Remote origins require HTTPS.
The example epoch belongs only to a disposable synthetic profile. Real deployment
identity epochs are maintained outside database backups. Ordinary deployments
leave this profile disabled; managed native keys then fail closed at the gateway.

Apply migrations before starting the native routes. The existing lifecycle
manager starts bounded retirement recovery and joins its worker on shutdown.
Interrupted key creation retains the original secret and operation identity;
request-time primary-database checks deny pending or revoked bindings regardless
of an ordinary key cache. Retired source metadata remains available to a fresh
approval for the same native account and installation.

Before restoring an old database, stop native traffic, advance the deployment
`authority_epoch` outside the restored data, and start the service with that new
value. Do not resume with the backup's old epoch. Restored tokens and keys remain
unusable until fresh browser approval; the cleanup worker retires old-epoch
credentials. This is deliberately an operational restore fence, not a claim that
a database can remember a revocation absent from its own old backup.

A small withdrawal-proof table retains hashes of replaced access credentials for
at most thirty days. It is necessary when a refresh committed but its response
was lost: the old credential can still withdraw its original grant, while normal
reads, refresh replay and inference remain rejected. The existing cleanup tick
prunes expired temporary proofs and authorization tickets. It never deletes
financial custody or retained per-key source history.

## Joined synthetic qualification

`TestNativeSubscriptionDesktopJourney` in
`backend/internal/app/native_subscription_scenario_integration_test.go` calls
normal `Initialize` and `Run`, uses the complete production migrations and
embeds the real frontend. Its fixture creates only an ordinary password account,
plan, two named routing groups and synthetic provider configuration. The rendered
subscription page buys through the real SDK host; signed completion evidence
creates the paid interval before Desktop starts. Browser login, explicit consent,
PKCE and managed-key creation remain ordinary production paths.

Prepare frontend assets with `make build-frontend`, run normal `make generate`,
and build the private payments host. Provide real Redis, Chromium and the actual
Desktop checkout. The Desktop child requires a genuine unlocked OS credential
store; an unavailable backend fails this qualification. The test does not enable
plaintext storage or inject native credentials into the client.

For the pinned Desktop consumer, follow the preparation sequence in the
[Native subscription qualification workflow](../../.github/workflows/native-subscriptions.yml).
Use its immutable `GETTOK_DESKTOP_REVISION` for the Desktop checkout supplied as
`GETTOK_NATIVE_E2E_DESKTOP_REPOSITORY`. The consumer requires its test-only denial
witness: the workflow checks the two fixture paths, verifies and applies that
checkout's patch, then rebuilds the payments host. Complete this preparation
before the final test command below; running it against the unpatched fixture
cannot qualify this consumer.

Set these explicit inputs in the process that invokes the PostgreSQL runner:

| Variable | Value |
| --- | --- |
| `GETTOK_NATIVE_SUBSCRIPTIONS_E2E` | `true` |
| `GETTOK_POSTGRES_BIN` | Absolute directory containing PostgreSQL executables |
| `GETTOK_NATIVE_E2E_PAYMENT_COMMAND` | JSON argument array containing absolute Node and payments-host `dist/test/synthetic-host.js` paths |
| `GETTOK_NATIVE_E2E_DESKTOP_COMMAND` | JSON argument array containing absolute Node and Desktop `scripts/e2e/gettok-native-desktop.mts` paths |
| `GETTOK_NATIVE_E2E_DESKTOP_REPOSITORY` | Absolute Desktop checkout directory |
| `GETTOK_NATIVE_E2E_REDIS_SERVER` | Optional absolute Redis executable; otherwise `redis-server` on `PATH` |
| `GETTOK_NATIVE_E2E_BROWSER` | Optional installed Chromium executable |
| `GETTOK_NATIVE_E2E_PNPM` | Desktop's pinned pnpm executable |
| `ELECTRON_OVERRIDE_DIST_PATH` | Optional installed Electron distribution |
| `DISPLAY`, `XAUTHORITY`, `DBUS_SESSION_BUS_ADDRESS` | Real graphical session and unlocked credential-store inputs |

Run from `backend` so PostgreSQL and every child share its network namespace:

```sh
tools/native-postgres.sh go test -tags=integration,native_subscriptions,embed \
  ./internal/app -run '^TestNativeSubscriptionDesktopJourney$' -count=1 -timeout=80m
```

The launcher writes separate exclusive mode-0600 browser and Desktop fixture
files. The synthetic checkout uses a disposable self-signed HTTPS certificate;
only the isolated purchase browser accepts it and only the exact native and
checkout origins are reachable from that context. Actual model requests use
loopback port 18423, fixed input price USD 0.001 per token and zero output price.
With the pinned consumer's patch, the selected catalog bounds input bytes at
262144, output tokens at 32000, accepted work at eight and cost at USD 263. The pinned OpenCode 1.19.5 default
output bound still requires observation in the actual joined request. The
tariff stays unchanged until accepted work drains.

After the Desktop child finishes, native SQL observations require USD 10 of
measured and customer-covered usage in the original paid interval, an unchanged
positive wallet of USD 100, positive settled usage in both profiles, applied SDK
receipts and no remaining active application grant after acknowledged disconnect.
Missing compiler, generated assembly, graphical, OS keychain or provider
prerequisites leave this joined scenario **NOT RUN / NOT QUALIFIED**; focused owner tests are separate evidence.

The status contract carries the original purchase's nullable
`cancellationEffectiveAt` independently of the paid-period end. Retained
settlement evidence whose Usage row is missing returns incomplete analytics,
including after ordinary analytics retention. Clients must preserve already
observed historical usage rather than treating that response as zero.

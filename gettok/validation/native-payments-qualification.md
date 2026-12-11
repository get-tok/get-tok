# Native payment qualification

Candidate evidence on 2026-12-06. This record covers the real payment SDK, its
public PostgreSQL/job owners, the native Go facade, and native financial SQL.
It does not claim the full browser/Electron application, live Paddle, production
merchant terms, physical PITR or HA are qualified. Production checkout remains
disabled. Exact reviewed source and packed SDK digests are retained in
`native-payments-reviewed-source.json`.

## Observed results

`native-payments-service.log` records eight native financial scenarios and four
calendar subcases passing against PostgreSQL 18.1 after the complete GetTok
migration chain. It also records the actual signed SDK → Go consumer scenario
passing. The focused Go test compilation names the real production adapter
files explicitly; it does not replace them with a fake repository and does not
claim the unrelated whole backend package or application compiled.

`native-payments-packed.log` records a native pnpm archive installed into a
clean external consumer, with the author's `dist` hidden during resolution.
Strict TypeScript 7 declarations and all four installed tests pass, including
the actual SDK/Go restore scenario. The public SDK archives are extracted from
the reviewed host artifact; no SDK source alias or private import is available.

Host strict TypeScript 7 build and Foundation 4.2.2 source dependency, DEV_ONLY
and REGISTRY checks passed. The five pinned vendor files are explicitly
included by Git and native package contents.

| Invariant | Nearest observed boundary |
| --- | --- |
| One paid effect under concurrency | Eight deliveries through two distinct NativeStore instances produce one native order/grant; duplicate ACK is idempotent. |
| Exact monthly intervals | February 28, leap February 29, April 30 and January 31 preserve exact microsecond bounds and the original monthly anchor. |
| Replays do not replenish usage | Initial usage 7 plus renewal usage 5 remains 12 after the original renewal replay and a newer positive revision. |
| Failed renewal creates no quota | `past_due` observation retains one order/grant, allowance 10 and usage 3. |
| Cancellation is lifecycle only | Scheduled/canceled observations create no quota; stale versions do not regress state; conflicting equal-version evidence is held. |
| Reordered renewal and late initial | Each paid transaction retains its own order; a late initial fact still uses its original exact period. |
| Adverse evidence is cycle-local | The original paid grant is held without changing consumed usage or an unrelated renewal. |
| Financial identity is stable | Application aliases do not create another cycle; overlapping periods and mismatched money/buyer/precision are held. |
| Conflict custody precedes refusal | Conflicting bytes and detached purchase identity are retained; the conflicting delivery receives no ACK. |
| Lost checkout response | Original request key recovers the SDK intent even after host catalog rollover; one provider mutation. |
| Lost consumer ACK | Native commit happens first; actual SDK delivery retry observes one effect. |
| Consumer rollback | Full native database dump is restored while both owners are fenced/drained; public producer recovery backfills original immutable bytes and restores one effect. |
| Producer rollback | Full disposable producer database is recreated and restored from its prepayment dump; public recovery detects missing evidence claimed by the intact native owner and refuses resume. |

Future paid evidence retains its future timestamps. Refusing inference before
that interval begins is qualified by the billing admission owner, not this
payment receipt store. The bridge uses a test HTTP receiver around the actual
native facade and SQL owner; production Gin routing still needs the joined app
gate.

## CI follow-up: scheduled lost-ACK recovery

[Native workflow 47603709141](https://github.com/get-tok/get-tok/actions/runs/47603709141)
ran commit `aa91abc421fdc53381ff79f3fa492f721e959348`. Genuine Ent/Wire generation,
compilation of the complete financial owner package, clean host installation,
strict TypeScript 7 and Foundation checks passed. All eight native SQL scenarios
and four calendar subcases passed. The actual SDK/Go scenario then failed its
50-second lost-ACK observation: the receiver had one paid grant/order and the
committed receipt, but had not yet observed the retry. The exact failed stage is
retained in `native-payments-ci-aa91.txt`; this CI run is not counted as a passing
SDK recovery or joined qualification.

The pinned SDK source `83d8a68fb6b65d4f745368021a374b38e9c311e0` sets a default
30-second failure cooldown in `adapters/jobs.ts` and a once-per-minute repair
schedule in `adapters/job-transport.ts`. Its installed pg-boss 12.38.0 has a
30-second scheduler monitor and five-second cron-worker poll. A 50-second wait
cannot cover that scheduled retry path. The fixture now allows 150 seconds only
for the deliberately lost ACK. It still requires an actual repeated applied
delivery, exactly one native grant/order, the original cycle and SDK identity,
one provider mutation, and both complete-owner restore checks. Runtime retry
configuration and SDK source remain unchanged. The independent Desktop reviewer
verified these installed defaults and the retained assertions.

The normal consumer-replay observation stays at 50 seconds: public restored
consumer backfill makes the deliveries pending, and ordinary job startup runs
an immediate repair. That phase introduces no deliberate callback failure.
Outer guards allow the retry and restore work to finish: 300 seconds for the
Node scenario, 330 for its installed-consumer command, and six minutes for the
Go bridge. Other package tool/install commands retain their original deadline.

The first corrected source-host scenario passed in 70.0 seconds, recorded in
`native-payments-retry-window-local.txt`. After the reported Go lint corrections,
the nativehost tests, fresh focused Go compilation, all eight SQL scenarios,
strict host/tools TypeScript build and the SDK/Go scenario passed again; that
scenario took 38.2 seconds. Cleanup changes retain primary SQL read errors and
cursor-close errors, and the fixture marks an ACK lost only after a real HTTP
hijack. They do not change payment effects or acknowledgment policy.

The final local installed-consumer rerun was killed during pnpm installation,
before its consumer assertions. It is explicitly **pending**, despite the
earlier installed-consumer pass on the prior frozen source. The complete latest
local transcript, including this failure, is `native-payments-ci-fix-recheck.txt`.
The next clean CI run must complete that gate and the joined application journey.
Post-formatter source and transcript hashes are retained under `ciFollowup` in
`native-payments-reviewed-source.json`; earlier evidence remains intact.

## CI follow-up: independent provider fixtures

[Native workflow 47605753426](https://github.com/get-tok/get-tok/actions/runs/47605753426)
ran commit `21835025b79bd9d74a674b7b444921adb4cd2b48`. All native SQL scenarios
passed again, and the actual source SDK/Go recovery scenario passed in 39.4
seconds. The clean archive installation and declaration check reached the
installed runtime tests. That second runtime scenario correctly retained held
receipts instead of granting its new payer the first scenario's transaction.
The failed installed stage is retained in `native-payments-ci-218350.txt`.

Both invocations had used the public fixture's fixed transaction and
subscription identifiers under the same merchant/environment, while the first
scenario deliberately retained its native financial effects. Changing an SDK
schema or producer namespace does not create another financial identity. The
fixture now creates distinct valid transaction, subscription, customer and
event references once per scenario. Those references remain fixed through
that scenario's checkout retry, catalog restart, lost ACK and both complete
owner restores. Merchant/application/environment, native deduplication and all
original financial assertions remain unchanged.

Strict source/tools TypeScript 7 compilation passed. Two actual source SDK/Go
scenarios then passed sequentially in one migrated native database, in 68.16
and 38.15 seconds, without deleting or resetting the database between them.
The final SQL witness asserted two retained paid cycles and grants, one
financial scope, and two distinct provider transaction/subscription identities.
The transcript is `native-payments-sequential-provider.txt`. The independent
Desktop reviewer inspected the fixture diff, pinned identifier contract and
successful transcript. This qualifies the fixture correction at the actual
owner boundary; the exact installed-consumer and joined CI gates remain
required. Latest source/transcript hashes are in `providerFixtureFollowup` of
`native-payments-reviewed-source.json`, preserving all preceding snapshots.

## Clean CI source and installed-consumer closure

[Native workflow 47607332348, job 145948829327](https://github.com/get-tok/get-tok/actions/runs/47607332348/job/145948829327)
ran commit `4d0b8d9c8dacc2616577f6caf3edbf9cd5b58b0f`. All eight native SQL
scenarios and the four exact-calendar subcases passed. The source SDK/Go recovery
scenario passed in 39.412 seconds; the actual clean installed archive scenario
then passed in 38.337 seconds against the same native database. Each Node pass
reported four tests, four passes and zero failures or skips, and the installed
gate explicitly completed its public declaration and service-consumer checks.
The deliberate bridge skip in the standalone SQL invocation is followed by
both actual Node-owned executions of that bridge. This closes the installed
fixture-identity recheck and replaces the prior local installation's pending
status for this exact source.

The same job passed the native client's three installed transport tests,
generation/declaration checks and archive comparison with the pinned Desktop
input. The job subsequently failed the joined application's exact-tag lint on
G702 in its child-process fixture. No joined application or Desktop journey ran
in that job. The completed payment/package boundaries remain qualified; the
joined gate remains pending its fixture correction and actual execution.

## Joined synthetic checkout compatibility follow-up

[Job 145958040608](https://github.com/get-tok/get-tok/actions/runs/47610251882/job/145958040608)
on `10985e8ace8091ad271387782f84a3ab7f233697` passed the payment source/installed
gates and the canonical Desktop build. The actual native application then ran
the browser purchase, which timed out at `signed-payment-confirmation` before
Desktop authorization or inference. The synthetic checkout certificate now uses
RSA 2048 with SHA-256 instead of Ed25519. HTTPS, the isolated browser's trust and
exact-origin restrictions, the confirmation form and signed SDK/native payment
ownership remain unchanged. Strict host/tools TypeScript 7 compilation passed.
All other 40 retained payment source files are byte-identical. The certificate
change is a compatibility correction pending the real CI Chromium popup/form
probe and joined confirmation; this record does not claim the timeout's cause
or the complete journey has been proven. Exact old/new source hashes are in
`syntheticTLSFollowup` of the existing source manifest.

## Production dependency audit

Read-only `pnpm audit --prod --json` checks against the frozen package lockfiles
both exited zero on 2026-12-06. The payment host reported 28 production and four
optional dependencies, with zero reported advisories in every severity. The
native client reported no runtime dependencies and no advisories. The raw
results are `native-payments-production-audit.json` and
`native-client-production-audit.json`. No dependency, SDK pin, lockfile or audit
exception was changed by these checks.

## Reproduction and CI inputs

Use Go 1.27.5, Node 26.12.1 (the package also permits the stated Node 24 LTS
range), pnpm 11.25.0 and PostgreSQL 18.1 tools. The PostgreSQL binary directory
must contain `initdb`, `pg_ctl`, `createdb`, `dropdb`, `pg_dump` and `pg_restore`.
The launcher creates and removes only fresh disposable test databases. Run it
as a non-root PostgreSQL user. All services are children of one command because
this executor isolates localhost between command invocations.

From `backend`, compile the focused actual-owner scenario binary and migration
entrypoint. The integration tag belongs to these test commands, not normal
application startup:

```sh
export GOTOOLCHAIN=local GOMAXPROCS=1 GOMEMLIMIT=384MiB GOGC=20
go test -c -p=1 -tags=integration -o /tmp/native-financial.test \
  internal/payment/postgres/native_recurring.go \
  internal/payment/postgres/native_evidence.go \
  internal/payment/postgres/native_lifecycle.go \
  internal/payment/postgres/native_evidence_integration_test.go \
  internal/payment/postgres/native_service_scenario_integration_test.go
go build -p=1 -tags=integration -o /tmp/native-payments-migrate ./cmd/native-payments-migrate
```

The observed local compilation additionally used the cached repository flag
`-gcflags=github.com/TokenFlux/TokenRouter/ent=-l`; the focused production files
do not import the unrelated Ent adapters. Shared Go cache paths were
`/tmp/native-gettok-go-build` and `/tmp/native-gettok-go-modules`.

Install/build the host with its frozen lockfile, then execute the actual native
and SDK scenarios together. `GETTOK_POSTGRES_BIN` is the absolute directory of
the PostgreSQL tools. The optional `GETTOK_PNPM_STORE_DIR` only shares the pnpm
content-addressed cache; it does not change package resolution.

```sh
cd ../integrations/payments-host
pnpm install --frozen-lockfile
pnpm build
pnpm foundation:check
pnpm foundation:assert-dev-only
pnpm foundation:assert-registry
cd ../../backend
export GETTOK_POSTGRES_BIN=/absolute/path/to/postgres/bin
export GETTOK_NATIVE_SERVICE_BINARY=/tmp/native-financial.test
tools/native-postgres.sh bash -e -c '
  /tmp/native-payments-migrate
  /tmp/native-financial.test -test.v
  cd ../integrations/payments-host
  pnpm test
  pnpm test:packed
'
```

The initial source and installed records used separate fresh launcher
invocations. The combined command retains one native financial scope, so each
scenario now also owns distinct provider identities, as checked by the
sequential actual-owner recheck above. SDK namespaces alone do not provide
financial isolation. With no
bridge environment variable, ordinary `pnpm sdk:check` explicitly skips the
durable integration scenario; that alone is not its qualification evidence.

The public producer recovery requires a stopped/drained runtime and its
borrowed database pool to remain owned until physical drains complete. The
synthetic test restores a complete logical dump, not selected payment rows.
For producer rollback it recreates only the loopback `*_test` database before
`pg_restore`; this avoids PostgreSQL inherited pg-boss constraint teardown while
preserving the complete original archive. Public recovery sessions, scan
completion, manifest page/digest verification and resume decisions remain SDK
operations. Native manifests export original raw messages and receipt digests.

## Joined synthetic checkout launcher

`dist/test/synthetic-host.js` starts the actual payment host and an isolated
HTTPS confirmation page. Required inputs are
`GETTOK_NATIVE_PAYMENT_SYNTHETIC=true`, `GETTOK_PAYMENTS_TEST_DATABASE_URL`,
`GETTOK_NATIVE_E2E_CALLBACK_ORIGIN`, `GETTOK_NATIVE_E2E_GROUP_ID`,
`GETTOK_NATIVE_E2E_PLAN_ID` and `GETTOK_NATIVE_E2E_PAYMENT_READY_FILE`.
The ready file must be absolute and absent; it is written exclusively with mode
0600 and includes host URL, separate service/callback secrets, catalog path,
scope, producer/consumer identity, checkout origin and temporary certificate.

The parent seeds ordinary login, plan, group and routing/pricing records. It
does not seed a paid grant or managed inference credential. The page's
`native-synthetic-confirm` button admits actual signed provider completion and
subscription events. Its paid interval is the current UTC calendar month,
allowance is USD 10, and admission terms are 262,144 input bytes, 32,000 output
tokens, two accepted slots and USD 263 per-request maximum. The joined model
tariff is supplied separately by the native owner. The isolated browser must
explicitly trust the temporary checkout certificate; normal transports retain
their TLS rules. SIGTERM closes admission and joins SDK work before pool close.

## Joined runtime request-profile correction

The joined Desktop fixture uses a 262,144-byte request ceiling for the complete
OpenCode team context, including MCP tool schemas and retained conversation after
restart. The synthetic purchase now matches that ceiling, retains 32,000 output
tokens and two accepted slots, and sets the per-request exposure maximum to USD
263 at the fixed USD 0.001/input-token qualification tariff. The USD 10 allowance
and provider/production terms are unchanged; this is only a synthetic test profile.

The earlier 65,536-byte / USD 66 profile reached Desktop readiness but failed
before the first user turn because it did not cover the actual qualified request
context. The 131,072-byte / USD 132 rerun passed the initial paid turns, tool read,
and detach, then failed on the first lead turn after restart. The synthetic ceiling
was therefore raised to cover retained conversation as well. Fresh strict TypeScript
7, installed-consumer, and joined Desktop qualification are required on the exact
updated heads. No joined PASS is claimed until those runs and retained evidence succeed.

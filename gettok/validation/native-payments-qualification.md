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

## Reproduction and CI inputs

Use Go 1.27.4, Node 26.12.1 (the package also permits the stated Node 24 LTS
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

The source and installed scenarios were observed in separate fresh launcher
invocations. Each uses unique native fixture identities and public SDK
namespaces, so the combined command also isolates scenario ownership. With no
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
allowance is USD 10, and admission terms are 65,536 input bytes, 32,000 output
tokens, two accepted slots and USD 66 per-request maximum. The joined model
tariff is supplied separately by the native owner. The isolated browser must
explicitly trust the temporary checkout certificate; normal transports retain
their TLS rules. SIGTERM closes admission and joins SDK work before pool close.

## Final source freeze

After the recorded passing runtime/installed-consumer qualification, canonical
Go formatting was applied and the joined synthetic checkout's output ceiling
was corrected to 32,000 tokens for actual OpenCode 1.19.5. Input limit, tariff,
payer concurrency and USD exposure remain unchanged. Final host strict TS7
source/tool compilation passed again; its log is `native-payments-final-ts7.log`.
The source manifest retains both original qualification digests and final
source-freeze digests, including a changed-file list. The joined actual-runtime
fixture remains pending its own execution and is not inferred from compilation.

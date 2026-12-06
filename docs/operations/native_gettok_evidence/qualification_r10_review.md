# R10 — independent qualification workflow review

Reviewer: native identity/client owner. This round reviews the root-authored
`.github/workflows/native-subscriptions.yml` and the surrounding public test
orchestration. It uses the identity and joined application implementation only
as interface context; it does not count self-review of those implementations as
independent evidence. Workflow execution remains **PENDING**.

The initial workflow SHA-256 is
`e73bdcb7af3e64fb340d80cf22cff7c2b3b9bebee3fe440a9428e997a5f523bb`.
The Desktop SHA placeholder is an explicitly pending pre-commit input, not a
finding. The job requires a forty-character hexadecimal revision and compares
the checked-out Desktop commit with that value before the joined run.

## Initial findings

| ID | Falsifier and source evidence | Minimal correction | Required recheck |
| --- | --- | --- | --- |
| R10-01 | A failed browser action must not publish a password or authorization callback query. The workflow retains the joined stderr log; Desktop's outer catch writes redacted evidence and then rethrows the original error. Playwright error messages can contain action values or navigation URLs, bypassing the evidence writer's redaction. The existing redactor also does not handle callback query fields. | Report a bounded failure code/phase without rethrowing raw browser errors; use bounded failure evidence or redact callback fields before retaining diagnostic text. Preserve finally cleanup and nonzero exit status. | Inspect the corrected outer catch and failure artifact; a synthetic failure containing a login value and callback code must publish neither value. |
| R10-02 | A successful run must prove Desktop consumes this GetTok owner's released client. The workflow independently checks the owner SDK and installs the pinned Desktop archive, but does not compare those artifacts. Their current local SHA-256 values match, which does not enforce future workflow executions. | Pack through the owner's pinned `sdk:pack`, compare its archive to Desktop's vendored archive, and retain the matching digest with source evidence. | Confirm the comparison fails on an altered archive and that the unchanged canonical owner pack matches the installed Desktop input. |

## Orchestration inspected

| Boundary | Assessment |
| --- | --- |
| Exact source | GetTok checks out the PR head SHA; Desktop uses an explicit immutable commit and verifies it. Payment SDK and native client are installed through repository lockfiles and packed dependencies. |
| Normal assembly | Normal generation must leave Ent/Wire unchanged. The joined Go binary compiles the actual integration/native-subscriptions/embed combination, after building the real frontend. |
| Actual payment owner | The workflow builds the production native financial test package, applies full migrations, runs real SDK/native custody and complete logical restore tests, then installs the host archive into a clean consumer. |
| Separate service lifetime | The PostgreSQL launcher creates separate native and payment databases in one command tree, retains durability settings and removes only its new cluster. The joined fixture owns Redis and the SDK host. |
| Real secure storage | Xvfb and an owned DBus session start an unlocked GNOME Secret Service. The actual Desktop checks the OS backend and rejects basic-text/unknown storage, then verifies safeStorage custody. No plaintext qualification fallback is selected. |
| Fresh installation | Each owner uses its declared package manager and frozen lock. Chromium comes from GetTok's installed Playwright package and Desktop receives that explicit installed package path. |
| Regression gates | This joined workflow supplements the existing CI. Existing `make test-integration` includes native auth, status/retention and API-key integration tests; the frontend job retains normal lint/tests, and ordinary Go/build gates remain unchanged. |
| Artifact scope | Upload globs select qualification logs, source receipts and explicitly written evidence JSON/screenshots. They exclude fixture credentials, SDK ready files, keyring/vault directories, browser URL records and database dumps. R10-01 must also make the selected failure output safe. |

The reviewer parsed the workflow and ran `bash -n` on all twelve initial `run`
steps. These syntax checks passed; no workflow command, GNOME session, application
or joined test ran as part of this review. Runtime installation follows the
workflow's selected distribution packages; this review does not claim a frozen
operating-system image or production provider qualification.

## Corrections and recheck

Both findings are closed in the source boundary. Desktop now wraps setup and
cleanup as well as the running scenario: the inner failure artifact contains the
constant `NATIVE_GETTOK_JOINED_SCENARIO_FAILED`, both reporters publish bounded
messages, and failure sets a nonzero exit code without rethrowing the original
error. Finally cleanup still runs. Browser diagnostics therefore do not cross
this outer process boundary through an uncaught original exception.

The workflow now invokes the owner's pinned `sdk:pack`, compares the complete
archive with the pinned Desktop's vendored input through a hard-failing `cmp`,
and retains the matching SHA-256. The reviewer ran that comparison on the current
archives: both equal
`bcd9ed64dcf793b66433d257726b5d07b1bc3f54f343cee477d167ea9efcff8b`.
The existing owner SDK generation/installed-consumer/pack log records the
canonical package creation; this review did not rerun that compiler.

The corrected workflow parsed and all twelve shell steps passed `bash -n`.
`R10` in the manifest pins the corrected workflow and outer-harness content.
At that initial closure, the Desktop revision still awaited its final commit pin.
The following publication recheck retains that history while recording the
concrete published input. Actual CI execution remains **PENDING**. These source
and syntax rechecks do not claim a successful GNOME, GetTok or Desktop journey.

## Publication input and failure recheck

The workflow follow-up now pins published Desktop revision
`cf068dc18f0cb61274694ed784f490db4e2ae0b0`. The GetTok source base for this follow-up
is `6363f0eb8e437664144755179fe7937f63c2c20c`. The manifest's separate
`R10.publicationRecheck` records the workflow and exact pinned Desktop files,
including the private-failure regression, under combined source digest
`8cfc7635948a23e285faeb9042862603e3a27e507867141487557632f4179cc5`.
The original source hashes remain unchanged in the preceding review record.

The final workflow parsed and all twelve shell steps again passed `bash -n`.
Its archive equality check, explicit Playwright package, real GNOME keyring,
separate migrated databases and normal application assembly remain present.
No command from those workflow steps executed during this source check.

The reviewer also executed the actual Desktop failure regression with Node
26.12.1:

```text
node --test test/scripts/gettokNativeFailure.test.mts
tests 1; pass 1; fail 0; skipped 0
```

The regression starts the real harness as a child process with a malformed
private fixture containing a synthetic password and authorization callback
code/state. It verifies exit status 1, a bounded failure message, and the absence
of those private values and the callback query. The executed harness and test
are byte-identical to the pinned Desktop revision. This closes the required
R10-01 failure-output recheck without starting Electron, the keyring or payment
collection. The full qualification journey still requires its actual CI result.

## Post-CI workflow input delta

The next root-owned workflow pins Desktop
`fe895d598a54a949b69f4fbf3e30b5fe95430b16` on GetTok source base
`aa91abc421fdc53381ff79f3fa492f721e959348`. Its manifest entry
`R10.postCIRecheck` records the complete reviewed file set under digest
`3b1d6d66a16c80221d1f974f923ce894a6dbc6ee8f064acb327a104fae7401d8`.
The reviewed outer harness, support and private-failure regression are
byte-identical to their previously tested `cf068dc` versions; that prior test
result remains evidence for those exact files, not a new execution.

This delta adds production dependency audits for both owner packages, runs the
actual private-failure subprocess regression in CI, and lints the joined
`integration,native_subscriptions,embed` application before compiling it. The
linter is installed using the repository's version file, and the normal wrapper
checks the executable version before running it. The canonical owner archive
comparison, exact source receipts, genuine GNOME Secret Service, separate
databases and restricted evidence upload remain present. The reviewer parsed
the final workflow and all 13 shell steps passed `bash -n`; no workflow
command executed during this source review. Both original findings remain
closed in source. Normal application integration CI has passed on the preceding
GetTok head, but the complete qualification workflow and actual secure-storage
journey remain **PENDING**.

## Joined exhaustion and executable-path follow-up

Reviewer: `payments_n0`, independent of the GetTok application fixture,
Desktop harness and root workflow authors. This follow-up starts from GetTok
`4d0b8d9c8dacc2616577f6caf3edbf9cd5b58b0f` and preserves the preceding snapshots.
The root identified the missing joined acceptance boundary; the next completed
CI run must establish both corrections at runtime.
The final workflow pins published Desktop
`45223b945593f9bc0369c4be39f15a3c531eb958`; the ten reviewed source files have
combined digest `094c77ed039f19be80d948f1222048cb1f57d4ed7d64a2ab3061d002ea9a065e`.

| ID | Observed gap | Reviewed correction | Required execution |
| --- | --- | --- | --- |
| R10-03 | The original joined harness stopped at USD 5 of a USD 10 paid allowance. Its focused SQL tests did not establish exhaustion in the actual Desktop/OpenCode journey. | After the existing cancellation/restart flow, the saved native lead makes an actual turn whose synthetic upstream reports 5,000 input tokens. Fresh native status must retain the original account, subscription, paid bounds and limit, with USD 10 used and zero remaining. A new lead message must receive an explicit native allowance refusal while the upstream call count remains unchanged. | Actual joined browser, payment, Electron, OpenCode and native SQL assertions; compilation alone does not close the finding. |
| R10-04 | Job 145948829327 failed exact application-tag lint with G702 at the shared child-process helper, reached through environment-selected command arrays. Source review also found that the compiled fixture's backend working directory made the previous relative source-root calculation wrong. | Resolve the fixed executable names `node` and `redis-server`; use fixed owner scripts beneath the absolute `runtime.Caller` source location and Node's `--` separator. Require the scripts to exist and remove the three workflow command/directory overrides. The shared helper and lint policy remain unchanged. | The unchanged exact-tag lint/compile gate and the directly executed compiled fixture must both pass on the next source. |

The refusal check follows the current message's existing runtime-delivery
identity and requires an explicit failed state plus
`USAGE_LIMIT_EXCEEDED` / `monthly usage limit exceeded`, or
`NATIVE_ALLOWANCE_UNAVAILABLE` / its native allowance message. The latter is
accepted only after the fresh original-period read has proved zero remainder.
Generic silence, timeout, authentication or request-profile failure cannot pass.
The upstream count is checked during observation and again after team stop.
Only the allowlisted refusal and controlled identifiers enter retained evidence.

The parent SQL witness compares the original purchase, SDK intent, both order
references, paid-cycle identity, provider transaction/subscription, financial
scope, exact cycle/grant bounds, payer, allowance, monthly anchor, funding and
paid terms before and after Desktop execution. It requires one purchase,
payment order, paid cycle, grant and provider transaction, two positive-cost
recipient keys, USD 10 actual/customer-covered cost, zero operator-covered cost
and the untouched USD 100 wallet. Admissions must retain the original
grant/cycle/group. The retired teammate's exact USD 5 bucket remains unchanged.
A canceled dispatched request may retain uncertain custody; the harness does
not delete that responsibility or fabricate complete lead analytics.

Independent workflow parsing and `bash -n` passed for all 13 shell steps without
executing those commands. The application owner prepared all seven exact SQL
witness queries against the full PostgreSQL 18.1 migration chain; the reviewer
read its successful transcript and matched the source digest. This establishes
schema/type/syntax validity, not the data assertions or a joined runtime result.
`R10.joinedBoundaryFollowup` retains the exact reviewed files and recheck scope.
Both findings are **SOURCE CORRECTED; ACTUAL CI PENDING**.

The preceding job's payment/package successes remain separate evidence:
[job 145948829327](https://github.com/get-tok/get-tok/actions/runs/47607332348/job/145948829327)
passed all eight financial SQL scenarios, four calendar subcases, source SDK/Go
recovery in 39.412 seconds, the clean installed-consumer recovery in 38.337
seconds, and native-client generation/installed/archive checks. Its later G702
failure occurred before the actual joined application or Desktop execution.

## Actual application gate and Desktop fixture typing recheck

The reviewer directly read completed
[job 145954876474](https://github.com/get-tok/get-tok/actions/runs/47609244913/job/145954876474)
on GetTok `31989247255a4c6fa0913011d5264f92d14393d5`. The unchanged exact
`integration,native_subscriptions,embed` lint reported **0 issues**, then the
normal application test binary compiled successfully. This closes the observed
G702 lint/compile failure. Execution of the compiled fixture and R10-03's actual
exhaustion journey remain pending: the next Desktop workspace typecheck stopped
on two incomplete cost literals in its retained-funding repository test.

The independently reviewed correction supplies that existing DTO's required
billable/API-equivalent fields and `api` billing mode for the synthetic 3-to-5
gateway values. It also checks the complete retained cost-5 object while keeping
the single-event, restart and immutable-funding assertions. Production code,
the joined harness, application fixture and gate configuration are unchanged.
The owner ran all 17 tests in that repository-test file successfully and its
focused TypeScript 7 check passed. The reviewer inspected the source and test
transcript; the local test runner's dependency-metadata warning means this is
recorded as a focused recheck, not a clean installed-workspace qualification.

The next workflow pins the published test-only correction
`cc9f9dcf8236cf2c0e162128bd7ca4bbcb1d1313`. Its workflow SHA-256 is
`22f847c210c97dd715ab3dc59aafba0326866e2eadfe3fe9f88f80088c010b84`;
the application fixture remains `4cd73971770020cfcf5bef6a43935ad21551759cc42fc490ac30f3ea2d546f21`.
The frozen canonical Desktop gate and actual joined runtime still require their
next CI result. No browser, Electron, OpenCode or exhaustion pass is inferred.

## Actual startup and synthetic checkout TLS follow-up

[Job 145958040608](https://github.com/get-tok/get-tok/actions/runs/47610251882/job/145958040608)
on GetTok `10985e8ace8091ad271387782f84a3ab7f233697` passed the canonical Desktop
typecheck/build and all preceding payment/client/application gates. The directly
executed compiled fixture resolved its source paths, started normal
`Initialize`/`Run`, and completed browser password login and purchase intention.
It then timed out at `signed-payment-confirmation`. Actual Desktop authorization,
inference and exhaustion had not started. The observed source-root resolution
and normal compiled-application startup close the remaining R10-04 execution
subcondition; the complete joined journey remains separately pending.

The payment owner changed only the synthetic checkout certificate from
Ed25519 to RSA 2048/SHA-256; the identity owner independently checked that line.
HTTPS, certificate SANs, scoped test trust, origin restrictions and signed
payment intake remain unchanged. The separate identity-authored browser probe
was independently reviewed by `payments_n0`. It uses the installed Chromium,
the same two-origin popup/form/CSP boundary and scoped certificate trust. RSA
must produce exactly one form POST and an awaited HTTP 200 for that exact POST.
Popup and response observers precede their clicks, and each pair is owned
through `Promise.all`, including expected timeout failures.
The old Ed25519 result is bounded diagnostic evidence, not a permanent demand
that future browsers lack support. No raw URL, certificate, secret or browser
exception enters its output.

The probe runs in a separate workflow step after Chromium installation, so its
explicit browser path is available through `GITHUB_ENV`. `pipefail` preserves
failure while the existing artifact glob retains its bounded qualification log.
The host's strict TypeScript 7 build, independent probe syntax check and all 14
workflow shell syntax checks passed. No local browser ran. Exact source hashes
are in `R10.checkoutTLSFollowup`, combined digest
`cec11ea24b688743bee02324ded076d778095f29145babbac6fa8e43537a2848`.
The compatibility correction, timeout cause and complete exhaustion journey
remain **PENDING ACTUAL CI**.

## Independent review of joined evidence corrections

Reviewer: `gettok_n0`, independent of the root-authored Desktop harness changes.
This review uses Desktop base `cc9f9dcf8236cf2c0e162128bd7ca4bbcb1d1313` and the
six formatted working-tree files below. It does not count the reviewer's native
authentication implementation as independent evidence. The combined source
digest is `f5c18b6384edd6b6df60b9b85311b6baa9cba4096b498632d552fbe33a57ed19`:
SHA-256 of UTF-8 records sorted by path, each containing the path, NUL, file
SHA-256 and LF.

| Desktop file | SHA-256 |
| --- | --- |
| `scripts/e2e/gateway-provider/mockUpstream.ts` | `f5532183a647c8619106eac93e28558c8ac9fbe94a4645dbe89c4578aed8ff66` |
| `scripts/e2e/gettok-native-desktop.mts` | `2e6d86d5fbc49bf6cf63933077ff3dc0d157a2faccb3a88ac0644ed65a72ad4f` |
| `scripts/e2e/gettok-native/support.mts` | `b836957d26a666d817f8508d60fa60964cf8f2e7d82ab866e87bd381446b8af5` |
| `scripts/e2e/gettok-native/usageProof.mts` | `30864e202c0ab3bd6a374cf4aff4ed994de351cede17c06e6f333f75062e263e` |
| `scripts/tsconfig/tsconfig.desktop-e2e.json` | `ef3aaa901b33cfa5661c343143394e57e135b2073c79362c7c4f26ae85e24890` |
| `test/scripts/gettokNativeEvidence.test.mts` | `4083a46e7eebba28b16614c3b6216a37f09cfe77ff0a5ca05f8fe5b5664c8151` |

These are the seven original inline findings on Desktop PR1362. Each was
validated against the current source before accepting its correction.

| Comment ID | Falsifier | Reviewed correction and recheck |
| --- | --- | --- |
| `4814983223` | Unrelated tool output containing the fixture heading satisfies the read proof. | The mock requires an actually issued read-call ID. The joined turn additionally matches its own scoped call/result events. A real HTTP regression rejects an unissued ID and accepts the matching read result. |
| `4814983226` | A Desktop cleanup/log-write failure leaves the fixture upstream listener open. | Nested `finally` blocks always reach upstream cleanup after the Desktop stop attempt. No raw cleanup exception escapes the bounded outer reporter. |
| `4814983229` | The wrapper exits while an Electron descendant still owns the profile, allowing an unsafe restart. | Reuse the existing process-group owner, await TERM/KILL completion and record group exit before clearing the app handle. A real child-process regression leaves a descendant alive after its wrapper exits and verifies complete group shutdown. |
| `4814986028` | An ordinary-looking run record passes despite sending the detached turn with native funding. | Ordinary and detached turns must carry the exact ordinary fixture credential fingerprint on actual HTTP requests. Native turns must differ; retained run provenance is checked separately. |
| `4814986030` | An earlier cancellation satisfies the new team-stop assertion. | Require the exact new request to remain held when stop is requested, then require a later cancellation event for that request ID. A real HTTP regression distinguishes two held requests and their separate cancellations. |
| `4814986032` | An unresolved renderer read prevents the polling deadline from ever being checked. | Race each in-flight read against the remaining overall budget, clear its timer and handle late rejection. A never-settling read reaches the deadline in the regression. |
| `4814986034` | Swapped GetTok/Other responses satisfy additive totals and tab-selection checks. | Require the known native bucket's exact cost in GetTok, the same contribution to All minus Other, and independent native/ordinary run membership and mutual exclusion. After each tab click, wait for rendered cost and run count to match its qualified source snapshot. |

The independent review also confirmed a flaw in the first replacement oracle:
summing raw ordinary ledger rows would include provisional native runtime rows
that the existing analytics owner suppresses or normalizes. The corrected check
sums all matching `byAgent` rows, allowing distinct agent IDs after relaunch,
and compares their native contribution to the independently observed cost-5
bucket. It does not duplicate the projection's attribution logic. Swapped source
responses still fail the known bucket and run-identity checks.

The root executed the new HTTP/deadline/process-group tests together with the
existing private-failure subprocess test: **5 passed, 0 failed, 0 skipped**. The
reviewer read that transcript and the tested source. Focused genuine TypeScript
7 diagnostics for the changed harness passed without diagnostics; the new test
is also included in the canonical Desktop E2E compiler configuration. These
checks establish their named test boundaries. Actual Electron/OpenCode route,
Usage-filter, cancellation and full joined financial assertions still require
the next pinned workflow run; source review and the small regressions do not
claim that journey passed.

## Actual embedded fulfillment and corrected Desktop publication

The completed qualification run [47615483163](https://github.com/get-tok/get-tok/actions/runs/47615483163)
used GetTok `4274c31c0c3e8fed2b0d4b9b409594465577916e` and Desktop
`cc9f9dcf8236cf2c0e162128bd7ca4bbcb1d1313`. All preceding payment, native-client,
application-tag lint/compile, clean Desktop install, workspace typecheck and
build steps passed. The actual browser then received checkout POST200, rendered
Active, and the parent SQL query found the paid grant and captured the original
payment identity. The Desktop harness exited1 before a secure-storage receipt.
The artifact SHA256 is
`72e5de44a9b18a5b2a03a67241174a3b8f25683d0bccda5f338365153fe6fec0`.
Electron readiness, native sign-in, inference and final exhaustion remained
unqualified in this run. All eight ordinary CI jobs passed on the same GetTok
revision.

The separate embedded-route regression incorrectly compared a public ACK with
internal receipt fields omitted by JSON. It now requires exactly the two public
fields, `messageId` and `bodyDigest`. Missing credentials and browser credentials
still fail; private authentication, original bytes, digest, key, one call, content
type and unrelated-path assertions remain. The fork inventory records the two
shared web files introduced by the already published routing correction.

The next workflow pins published Desktop
`a09180a52f0528c903958dda26a59c0884558879`. Its source corrects the reviewed
authorization, recipient cleanup, model selection, ordinary-lead credential and
Usage-history defects. Desktop's R3/R9 record contains the per-finding evidence.
The authentication reviewer independently accepted the final UI and ordinary-lead
files; the payment reviewer accepted the final bounded startup diagnostics.

| Evidence correction | Focused verification |
| --- | --- |
| Require exact assistant output instead of a quoted error or thinking preview | New failing regression, then exact-output case passes |
| Compare complete paid-period values and resample the native snapshot with both UI surfaces | Two failing regressions, then numeric-boundary and intervening-publication cases pass |
| Preserve only finite public startup stages, failure classes, exit codes and boolean markers | Private sentinel inputs do not enter serialized diagnostics |

The final two Node evidence files passed all nine cases without skips, including
the existing HTTP tool/cancellation and surviving-process-group checks. Genuine
TypeScript7 projections passed for the complete evidence import graph and ten
ordinary-lead/main and Usage files. The final mounted UI run passed165 cases,
all117 changed production-source paths passed Prettier, and fast ESLint reported
zero errors across58 changed source/test paths. Existing runtime-artifact,
source-size and provisioning guards passed. These scoped checks supplement the
unchanged full repository CI; the earlier local full workspace attempt ended
with resource exit137.

Startup diagnostics add observability for the next actual run. They do not
establish the cause of the observed process exit. The real launch command,
OS-keychain requirement, archive equality check, financial witness and full
exhaustion assertions remain mandatory. The published combination still needs
the complete joined result and final repository gates.


## Final-plan witness follow-up after 328b

Observed pair: GetTok 328b1e65fbfbe7a696e759810a2b16621f191b8c and
Desktop a09180a52f0528c903958dda26a59c0884558879. Native qualification
[47619421754](https://github.com/get-tok/get-tok/actions/runs/47619421754),
job145986896134, failed at Desktop startup. Earlier payment SQL, source/installed
SDK, native-client generation/archive comparison, Chromium TLS, exact-tag
application lint/compile, both embedded-handler cases and clean Desktop
install/workspace TS7/build passed. Browser checkout POST200, Active, native
paid-grant SQL and original identity capture passed. Desktop authorization,
inference, exhaustion and final joined financial assertions did not run.
Artifact SHA256:
`ab6a78da602121772aa4f1981edce26b43de9303825ef193df57f9e23e4a377f`.

All eight normal CI jobs passed in
[47619421744](https://github.com/get-tok/get-tok/actions/runs/47619421744),
as did fork inventory, Security, Protocol Lab and Shared Identity on 328b.
These do not qualify the next revision. Desktop Full qualification and selected
packaged CI remained queued at the latest read, without a demonstrated
scheduler/approval cause; neither is a pass or waived gate.

### Startup finding

The safe receipt shows package-manager exit1 before every runtime/CDP/keychain
marker. Independent pristine offline pnpm11.22.0 experiments found: inherited
CI/PNPM_HOME passes unchanged; dropping both fails with
ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY; CI alone passes unchanged;
PNPM_HOME alone passes with implicit reinstall. Pinned pnpm source explains
the install-context mismatch. Raw CI child output was deliberately not retained;
this is a matching reproduction. Both parent Go and Desktop fixture preserve
the inherited values without defaults, verification bypass, profile sharing
or a keychain substitute. The Node regression also excludes parent HOME/XDG
and an unrelated private sentinel. Actual corrected startup is pending.

### Required additional witnesses

| Plan boundary | Real owner and assertion | Execution at publication |
| --- | --- | --- |
| A12 scope | PostgreSQL native store rejects wrong client/resource, account, installation and origin; rightful scope remains usable. | Six subcases PASS in 1.233s. Source and recovered observed-log hashes match the original; no unretained raw shell exit is invented. |
| A18 installed TS/Go | Actual public native package calls registered Go routes backed by PostgreSQL. Exact large decimal ID, absence, typed refusal, abort, and committed-lost-refresh SQL invariants remain required. | Independent source review and strict TS7 entry PASS; actual Go/HTTP case pending native CI. |
| Q14/P14/D15 successor | Real native resources/keys/subscriptions/admissions deny early future spend, hand the existing key to the started successor at the fixed server deadline without secret/revocation-authority replacement, retain old usage/wallet and reject stale authority/selection. Late original publication is harmless idempotent success. | Independent source review; PostgreSQL test pending normal integration CI. |
| Accepted completion recovery | Registered usage worker retains a measured completion through forced apply failure and manager stop; fresh stores/composition settle once and repair raw Usage and both rollups. | Independent source review; normal integration CI pending. |
| Revocation recovery | Actual native worker and key owner retain committed withdrawal through forced deletion failure; fresh composition completes the exact tombstone while preserving history and unrelated keys. | Independent source review; normal integration CI pending. |
| Populated legacy upgrade | Real pre-324 history and production324/325 preserve complete committed wallet/key/Creative Studio/provider/plan/order/subscription/Usage/billing/dedup rows, old ledgers and the entire new ledger on replay. All ten native custody tables stay empty; ordinary window mutation is allowed and rolled back. | Reconstructed source independently re-reviewed at its new hash; Docker-backed normal integration CI pending. |

The lifecycle tests restart registered managers and reconstruct stores/providers;
they do not claim OS process restart. The complete joined run separately owns
Desktop process restart. Local Go compilation never reached the new assertions:
exact tags lacked real embedded frontend assets, canonical frontend builds
hit resource limits, and a later integration compile was killed in an AWS
dependency. No fake assets, altered tags or reduced CI gate was introduced.

The selected native expression is
`^TestNative(InstalledClientGoBoundary|PaymentEvidenceEmbeddedRoutes|SubscriptionDesktopJourney)$`.
Both previous selected cases remain mandatory. The three new app test files
are explicit fork entries. Witness additions change no package archive, owning
SDK, migration or production financial rule. Twelve confirmed Desktop comments
and the independently found cleanup-dispatch race are tracked in the existing
Desktop R3/R9 record. Final source hashes belong to R10.finalPlanWitnesses
in the existing manifest; final-head CI and joined execution will be linked
in the implementation PR after they complete. Pending is not passed.

The independent payment reviewer also found and verified a Desktop live-worker
race after a canceled exchange stored unknown. A new browser attempt is now
refused until that exact worker settles, preventing its later recovery read
from overwriting the successor. Its controlled baseline failed first; the final
authentication/store/composition run passed 38 cases without skips. Lead/Usage
and real JSON-ledger cases passed 73. The four UI and draft-ownership files
passed 168 cases. After the public feature boundary correction, all 32 affected
MemberDraftRow cases passed again; the other 136 retain their preceding result.
The final UI strict TS7 projection passed again, as did the combined 14-root
main/authentication/Usage projection and the complete changed evidence graph.
All 13 Node evidence cases passed without skips. Canonical formatting and the
unchanged source-size guard passed; final fast ESLint checked all 28 changed
TS/JS paths with zero errors and 14 warnings. Runtime-artifact and provisioning
architecture guards passed on the combined final source.

Desktop revision `c53245f26eca293099b17e4a7270c327b8cca5ca` contains these
reviewed corrections and is the immutable workflow input. GetTok's canonical
`make GOTOOLCHAIN=local fmt fmt-check check-docs` passed before publication.
These focused local results do not replace the final published full repository
or joined gates. The publication manifest retains the pending execution status
until actual CI and the complete journey finish.

## Actual e087 results and draft launch follow-up

GetTok `e0873f12a82ae1cf35e5595968cc28be9d4e3e93` and Desktop
`c53245f26eca293099b17e4a7270c327b8cca5ca` reached actual Electron
authorization in native run
[47628464806](https://github.com/get-tok/get-tok/actions/runs/47628464806).
The source and installed Payments SDK recovery suites each passed all four
cases without skips. The native SQL payment suite and calendar boundaries,
native-client generation/archive comparison, browser checkout TLS, exact-tag
application lint/compile, both embedded-route cases, clean Desktop install,
full unchanged workspace TS7 and build also passed.

The installed public-client Go boundary passed in 10.54s. Its preceding source
selected the default Docker fixture. Independent review then found that the
documented native PostgreSQL launcher did not select that same fixture for A18.
The existing A18 entry now requires explicit synthetic enablement and the
authorized loopback *_test DSN before setting TOKENROUTER_TEST_POSTGRES_DSN.
The shared fixture still validates the URL, creates and migrates a fresh random
database, and cleans up only its own database. No SQL assertion or application
contract changed. The new DSN-selection path requires the next actual native
CI; the preceding Docker-backed pass does not establish its execution.

### Actual joined failure and correction

The bounded artifact15979406408 has SHA256
`76e8c97b05b089ecc5bcddf43d32a854ebd0078641b116b14fab8d0455c3a79d`.
It records ready main/preload/renderer/runtime/CDP, actual gnome_libsecret
custody, browser PKCE authorization, the shared status UI, one active native
paid grant and distinct lead/teammate credentials. Same-runtime ordinary detach
and the mixed-provider picker segment completed. The paid window was still
limit10/used0/remaining10; this is not final financial evidence.

The parent joined Go case failed in 111.62s before provisioning any team
runtime. Source inspection established that the harness saved a config-only
draft and called bootstrapOnly, which reaches the existing Desktop owner's
“Finish team setup first” refusal. The private error itself was not retained
in the bounded artifact; this diagnosis comes from the actual request and owner.
The corrected harness reads and requires an empty saved prompt, then uses the
ordinary launch owner to materialize the first draft. Both later launches retain
bootstrapOnly. Fixed request/acceptance receipts and phase labels expose this
boundary without private request contents or changed runtime readiness checks.
Actual inference, cumulative Usage, tools, cancellation, process restart,
exhaustion and final SQL remain unqualified until the next complete run.

Desktop `446d58154653b961eb4035f5f7d6de842b48ed18` contains this correction
and the independently reproduced saved-lead model-route correction. The main
binding owner projects its exact canonical route; the existing launch scope
accepts the current raw model or that exact route and rejects another binding,
model or runtime. The three nearest test files passed all26 cases. The harness
passed all53 existing HTTP team-route cases, including saved-draft materialization
and bootstrap-only refusal. Both lanes passed genuine strict TS7 projections,
canonical formatting and fast ESLint without diagnostics. GetTok and payment
reviewers independently accepted the final harness hashes, and root/payment
review accepted the final route projection. Retained local dependencies are
preflight evidence, not the next published full qualification.

### Actual normal CI and remaining execution

All eight jobs passed in
[47628464913](https://github.com/get-tok/get-tok/actions/runs/47628464913).
Its tested merge93343dba295ca73d767382af6ed64f2b879c605f has the same source
tree as e087. Unfiltered uncached integration passed for app490.043s,
identity/postgres258.688s and migration integration73.402s. The exact sources
contain ordinary non-skipping A12, Q14 successor, completion recovery,
revocation recovery and populated legacy-upgrade tests. The package summaries
establish their execution; no nonexistent verbose per-case timing is claimed.
Fork inventory, Security, Protocol Lab and Shared Identity also passed on e087.

The A18 correction passed canonical
`make GOTOOLCHAIN=local fmt fmt-check check-docs` in122.168s without source
drift. The new Desktop SHA is pinned immutably in native qualification. Final
published-pair native execution and required repository gates remain pending.
The Desktop Full qualification and selected packaged runs were still queued
at the latest review. New c532 review6209581250 claims about auth cleanup,
draft ownership and infrequent Usage repair are independently under review and
correction; this follow-up does not claim their closure. No required gate is
waived, and queued/running/skipped results are not passed.

## Actual 6f57 execution and Desktop ownership follow-up

GetTok `6f57d042fd1e27be5b6e6e83edcf452c9269da1b` with Desktop
`446d58154653b961eb4035f5f7d6de842b48ed18` ran in native qualification
[47631235197](https://github.com/get-tok/get-tok/actions/runs/47631235197).
All 23 preceding steps passed, including source and installed payment SDK
recovery, generated/native-client archive equality, both embedded-route cases,
clean frozen Desktop installation, unchanged full workspace TS7 and build.
The installed public-client Go boundary passed in 1.39 s through the documented
launcher's authorized PostgreSQL selection. The unchanged disposable fixture
still creates/migrates its own random database and cleans up that database.

The actual saved-draft first launch was accepted. Desktop startup, genuine
gnome_libsecret custody, browser PKCE, shared status, distinct managed lead/member
credentials and the mixed-provider picker/same-runtime detach segment completed.
Primary OpenCode readiness then rejected selectedModel as not provider-qualified.
The parent joined Go case failed in 363.98 s; secondary bootstrap proofs did not
produce a usable primary lead or qualify actual paid inference. Tools,
cancellation, cumulative Usage, Desktop process restart, exhaustion and final
financial SQL were not reached. Artifact 15980592318 contains 20 verified entries
and has SHA256
`cefa84b2fea70712a47dfa9d1b56282d55e955828f6016164d49e93033f6299c`.
The exact runtime-progress entry has SHA256
`b94aad02f642acdf5103403e32e6ed5f853fe721c078e648e6e8a6c48b1f9c5b`.
This is an observed failed journey, not a completed financial witness.

All eight normal CI jobs passed in
[47631235225](https://github.com/get-tok/get-tok/actions/runs/47631235225).
The tested merge fcdf0315cbad97b7469abf90e8dd6e09d592f2b5 has the same
tree 755bedd94c0a3a95691f3c156584e24ec38842c6 as published 6f57. Actual
unfiltered uncached integration passed for app 503.773 s, identity/postgres 263.423 s
and tests/integration/migrations 74.319 s. The ordinary non-skipping A12, Q14 successor, completion
recovery, revocation recovery and populated legacy-upgrade witnesses are included
by those package results and exact source; no verbose individual timing is
invented. Fork inventory 47631235223, Security 47631235177,
Protocol Lab 47631235194 and Shared Identity 47631235246 also passed.

The subsequent Desktop review 6209581250 corrections preserve the existing
authentication, renderer-draft and Usage owners. Queued revocation rereads
current custody and fences the exact dispatched grant; post-custody cleanup
cannot restore obsolete sign-in state. Fresh durable JSON confirmation no
longer rewrites a previously read snapshot, and first installation identity is
created exclusively. Saved funding is keyed by source identity; ordinary detach
updates that baseline. Failed provisional cleanup remains exact, observable
after remount and retryable, while cleanup/query pending blocks stale saves.
The literal backend save/remove ordering claimed in 4815955538 was not confirmed
because the operations share a configuration lock; the related renderer stale
submission was reproduced and corrected. Historical Usage repair now persists
a fixed sweep endpoint so a moving UTC date cannot indefinitely delay wrap.
Missing observations are still not treated as zero.

The final full nearest-file runs passed 44 authentication/store/composition,
95 draft/picker/MemberDraftRow and 43 importer/JSON-repository cases, all without
skips. New regressions failed first on unchanged production source. All fourteen
changed paths passed scoped canonical formatting, genuine strict TS7 projections
and unchanged fast ESLint; the existing source-size guard passed. Root and
independent owner reviewers checked final source hashes and observed receipts.
These retained-dependency checks do not replace clean final-head qualification.
Desktop's existing R3/R9 record gives the per-comment disposition.

The remaining primary-readiness defect must be corrected and verified through
the real owner before the next publication is accepted. The full joined run and
mandatory repository checks must then pass on that final pair. Desktop Full
qualification and selected packaged runs remained queued at the latest review;
the successful GetTok checks do not waive them.

### Saved draft custody and bounded primary observations

Independent investigation reproduced a separate Desktop recovery defect: a
committed config-only draft has team metadata and teammate rows, but no explicit
lead row or runtime config. Main gateway recovery consequently retired the saved
lead after document closure or startup. The existing roster reader now uses the
canonical TeamMetaStore existence check and strict reader for that implicit lead
only, preserving member metadata, tombstone, runtime-config and trash guards.
Unreadable metadata retains uncertain custody instead of implying abandonment.
Four regressions failed against unchanged production; the final complete recovery
and IPC files passed all 29 cases without skips, with strict TS7, formatting and
fast ESLint passing without diagnostics. Root and the independent Desktop reviewer
accepted the final two source hashes. This is a confirmed owner-close/restart
correction, not an established explanation for the preceding first-launch failure.

Actual constructed-service diagnostics on unchanged production captured the
correct qualified route through preparation, createTeam persistence, aggregate
launch and primary adapter input when the managed binding exists. The runtime
boundary was intercepted; no real CLI success is claimed. The joined harness
adds bounded observations of real saved bindings and model comparison flags,
requiring the same selected lead/member sources after save and the canonical lead
route after acceptance. It does not change launch inputs, runtime readiness or
any financial assertion. Actual diagnosis and complete qualification still depend
on the next published-pair execution.


## Actual 724e repository checks and per-project follow-up

GetTok `724e918879d1680cc6218ada69f05f24ec86ca2e` passed all eight normal
CI jobs in [47635561414](https://github.com/get-tok/get-tok/actions/runs/47635561414).
The actual checked-out merge a01fb9b103ad5bea820997a318e3c801a7331ae1 has
tree 2979b64eb21831b9a606346c1994d840331346b0, equal to the published
GetTok source. Unfiltered make test-integration with GOFLAGS=-count=1 passed:
internal/app 373.186 s, internal/identity/postgres 204.007 s and
tests/integration/migrations 46.366 s. The same ordinary mandatory witnesses
remain included by exact source and unfiltered package results. Fork 47635561377,
Security 47635561384, Protocol Lab 47635561386 and Shared Identity 47635561356
also passed. This does not establish a completed joined Desktop journey.

The Desktop investigation found a difference missed by the preceding shared-mode
diagnostic: the actual Create form uses per-project history. Its existing context
owner launches a physical copy, while GetTok funding remains with the logical
team. Real config-only save, registry and materializer regressions reproduced
three missing route/source-provenance failures on unchanged gateway integration.
A separate member serializer regression reproduced two failures: generic model
inference discarded an explicitly selected native raw model despite its current
OpenCode receipt. Narrow corrections remain in the existing app-shell gateway
and member serialization owners; there is no new financial owner or SDK change.

The prior harness also incorrectly required the logical definition's saved model
to become a qualified physical route immediately after acceptance. The corrected
scenario keeps strict real readiness, obtains the owner-verified ready physical
context through the public API, validates its current qualified runtime models
and materialized sessions through getTeamAgentRuntime, and uses it for real
runtime calls. The snapshot must match the physical team and accepted parent run.
Saved participant metadata preserves authored intent, including raw models, and
is not required to persist a transient execution route. Logical funding/source
identity and cumulative bucket identity
remain unchanged. Usage's logical scope includes only verified owned project
contexts so its paid bucket and physical sessions are visible together without
duplicating costs. Source validation and the next actual pair remain mandatory.

### Actual 724e / f0ad joined observation

Native run [47635561437](https://github.com/get-tok/get-tok/actions/runs/47635561437)
tested Desktop `f0ad704356cd01d8c1e7e1cda96f87e8e440ddfc` against
GetTok `724e918879d1680cc6218ada69f05f24ec86ca2e`. All 23 preceding
steps passed, including clean frozen Desktop install, full unchanged workspace
TS7/build and the source/installed payment SDK recovery cases (four cases each,
zero skips). Within the journey step, A18 passed in 1.52 s and both embedded-route
cases passed before the parent journey.

The parent journey failed in 364.54 s. The actual saved and accepted-launch
receipts preserve the exact lead/member source and key identities. The logical
lead model still matches its raw selection and does not match its qualified
execution route. That invalid harness assertion failed before the readiness
poll, so this attempt provides no new primary-readiness observation. No runtime
progress, paid user turn, tool, cancellation, Usage, restart, exhaustion or final
financial SQL witness was emitted. The owned Desktop process group exited.
The corrected physical-context assertion above is justified by these actual
receipts; the complete journey must still pass after publication.

Artifact 15982008715 has 20 verified entries and ZIP SHA256
`128ddd80fa8b09a39466c47bab2c644169fc89cb9fc5c1d5a0a06faf91dff461`.
Its accepted-launch receipt SHA256 is
`b9df5fac91086b4e81c8051cd0e5656be16809d99be9ff384eaeed97b30adefc`;
its saved-binding receipt SHA256 is
`132f9012c7035e5084f2d4efa504d9fc9ab6b2a0a31c907d01a6473644960bd7`.
Source pins match this exact pair, runtime 0.0.161 and the unchanged native
client archive. This failed attempt is not counted as a joined pass.

### Focused verification of the per-project corrections

The final complete nearest-file runs passed 16 gateway launch-owner cases,
35 member serializer cases and 15 analytics-owner cases, all without skips.
Each new defect first failed on unchanged production source. The gateway owner
and analytics owner/test projections passed genuine strict native TS7 without
diagnostics. The six serializer/caller roots passed their genuine strict
projection; a later test-only cleanup replaced ten pre-existing any casts with
the actual input type and also passed a separate strict test projection.
No runtime fixture values or assertions changed in that type cleanup.

Canonical formatting, existing fast ESLint and unchanged file-size guards
passed for all three owner deltas. The serializer callers retain eight prior
hook warnings; TeamDetailView retains three. The latter action change was
format/lint/size checked and keeps the original line count; full workspace
type qualification remains a CI gate. A Usage test type import was reordered
after its successful test/type run; its production source stayed unchanged.
Root and independent reviewers checked these owner changes and exact final
source hashes. These checks use the retained local dependency tree and do not
claim clean installation, actual CLI execution or a complete joined pass.

Pre-publication review also rejected a proposed assertion that physical saved
member metadata must contain runtime routes. That existing persistence owner
preserves caller intent, and relaunch can restore the raw lead model as well.
The final harness reads current runtimeModel and materialized session identity
from the public runtime snapshot, requires the exact verified physical team
and accepted parent run, and retains subsequent real wire/auth/cost checks.
No persistence or readiness contract was changed to accommodate the harness.
The complete next published-pair journey and mandatory final-head CI remain
required; queued, skipped and failed results are not passes.


### Actual 0b21 / fa64 runtime-readiness observation

Native run [47639165435](https://github.com/get-tok/get-tok/actions/runs/47639165435)
tested Desktop `fa64ed31823438c266e5f19321131ad7623d8242` against
GetTok `0b21f05bac240c964508441c201ba5970a58a6ea`. All 23 preparation
steps passed, including the clean frozen Desktop installation, unchanged full
workspace TS7/build and native archive comparison. The real payment host's source
and installed-consumer suites each passed four cases without skips. Within the
journey step, A18 passed in 1.51 s and both embedded-route cases passed.

The saved receipts now preserve the metered member's selected model and explicit
OpenCode runtime as well as both original participant keys and source identities.
The first launch was accepted, but its actual readiness poll observed failure.
The primary reported `exception:live_config:Error` during post-probe authority
refresh, followed by 15000 ms `/session/status` timeouts in the primary, metered
and ordinary lanes. The exact runtime source identifies the first diagnostic as
a failed live-config read; a configuration-field mismatch has a different
rejection class. It does not establish that another participant changed the
selected model or credential. A successful current runtime-model/session witness
was not reached, and no cause is inferred merely from the absence of the older
provider-qualified-model error.

The parent journey failed in 243.29 s before the first explicit user turn.
Browser authorization/shared status and the mixed-provider selection/detach
receipts passed, and the owned Desktop process group exited. Paid lead/member
turns, tools, cancellation, Usage, restart, exhaustion and the final SQL witness
were not executed. Bootstrap inference is also unproven: the failed published
harness did not retain upstream call observations, and its prelaunch used=0
receipt cannot establish absence of requests.

Artifact 15983304938 has 21 verified entries and ZIP SHA256
`c08b7d1f8fd6757fc7d7216ab4eddeef79f078e1ac53d9d27de8e075821a0753`.
The actual runtime-progress receipt SHA256 is
`8f063f74027ca36ca1aab99b3980826fab66fa928f8dbdd18763f026d8890c9b`;
the saved participant receipt SHA256 is
`acebd72a4a963b8042277b030cf9265084232295bf12764241f7abf24c7f4e42`.
Source pins match this pair, runtime 0.0.161, OpenCode 1.19.5 and the unchanged
native client archive. The full job log SHA256 is
`dbb138fd78769452b07207717b3d0e8aecb2fcf5522d00c53f21f3398aa6f151`.

GetTok's separate normal CI 47639165397 passed all eight jobs on this head;
fork 47639165446, Security 47639165384, Protocol Lab 47639165415 and Shared
Identity 47639165361 also passed. Unfiltered uncached integration execution
passed internal/app in 235.719 s, identity/postgres in 112.789 s and the integration
migration package in 29.180 s. Its checked-out merge
`4285bc785732ca1bfa2127477c6d3bf6cf1e97e7` has exactly the published head's
tree `777d10af01ae1d1fd5afd04d4b09db448eda5951`. These results do not
qualify the failed joined runtime or Desktop's separately queued required gates.

The failure-observation correction retains the same public upstream call/event
metadata already used on success, with explicit before-cleanup and
after-upstream-close phases. No request body, header, prompt, tool result,
credential, raw configuration or process log is added. An empty call list means
no recorded valid supported POST reached the synthetic upstream; it is not proof
that no native admission or other HTTP attempt occurred. The existing 13
failure/privacy/evidence/cleanup cases and strict harness import graph passed,
as did formatting, fast lint and diff checks. Independent review accepted this
observability change; it does not fix or qualify runtime readiness.

### Separate engine and native-custody diagnostics

The isolated diagnostic with the exact OpenCode 1.19.5 binary completed in
8.747 s and observed the expected synthetic `PONG` after one upstream request.
After that turn and its abort cleanup, authenticated direct HTTP reads of health,
config, agents, MCP
and session status returned 200 in 2 to 9 ms. The process exited. This establishes
the engine's behavior in that isolated direct-HTTP run; it does not qualify the
native runtime transport or the joined Desktop scenario. The result SHA256 is
`b1b735275d909b7b6658769651db8628e3f91b8c96ad95f484ccaa05d6570590`.

The exact runtime 0.0.161 CLI was also invoked locally with its actual MCP source,
a fresh synthetic profile and required execution proof. It returned
`unknown_error/native_custody_protocol`, with launch denied, before publishing a
native host reference or reaching the upstream. The required native helper's
`AF_UNIX/SOCK_STREAM | SOCK_CLOEXEC` operation returns `EPERM` in this executor.
This platform restriction occurs before native measurement and does not explain
CI's later post-probe config/status failure. The local native result SHA256 is
`a2ea0f2e9a48218cbd4793407333b92c25280b9ec5d80229b7dbf1578321c38e`.
No runtime, custody, timeout or readiness rule was changed.

The updated failed-journey path records a bounded control-plane observation
before stopping Desktop. It reads only fixture-owned native references, checks their process
identities and sends unauthenticated loopback requests. The receipt contains
process-presence observations, endpoint names, statuses and timings. HTTP 401
means the listener and authentication middleware responded; it does not establish
a successful config read or native authority check. No private header or response
body is used as diagnostic evidence.

After the genuine journey step fails, CI invokes a separate diagnostic with
a fresh synthetic profile, the same verified runtime and engine binaries, and
the current actual MCP source. Required execution proof remains enabled. This
step preserves the original failed outcome and uploads only its sanitized JSON
receipt. Its result is separate from the financial scenario and cannot establish
paid-period, cancellation, Usage or final SQL success. The next published pair
still requires the complete joined journey and all mandatory repository gates.

The final failure/evidence suite passed all 15 cases with zero skips in 10.352 s
on the corrected helper. It exercises actual unauthenticated HTTP, private-header
and body exclusion, stale/foreign/invalid-owner refusal, the shared observation
deadline and the existing descendant-process cleanup. The helper also retains
observed process identities across receipt removal and keeps cleanup unconfirmed
when those identities were not captured or cannot be read. An expired observer
deadline prevents a later HTTP request after filesystem reads finish. Root and
independent review required these checks before publication.

The complete harness import graph passed genuine strict native TS7 after the
cleanup correction, and formatting, fast lint, file-size and diff checks passed.
These are checks against the retained local dependency tree. The fresh diagnostic
uses a separate direct synthetic provider with an 8192-token output limit; the
paid scenario retains its original GetTok route and purchased request profile.
Actual execution through native custody, the complete joined outcome and required
final-head CI remain pending the next published pair.

### Total completion bounds and final provider request

Native run [47645878766](https://github.com/get-tok/get-tok/actions/runs/47645878766)
tested GetTok `018fff761d1ed8dc9f4b6ffe0963498b3b9fee90` with Desktop
`5a586d7612e2d5f29b894179ea6e4fb118e082a4`. All preparation steps passed,
including the clean frozen Desktop install, full strict workspace TS7 and build.
The joined journey failed after 240.60 s before paid lead/member turns. A18 and
both embedded callback cases passed separately. Artifact 15987085671 has 24
entries and ZIP SHA256
`d98426317489aa7cc7bfcb3a9290f899c125f8751e4ce21d3129a7a733f40952`.
Separate normal CI 47645878736 passed all eight jobs on that GetTok head. These
results do not qualify a full financial journey or the next changed source.

The primary trace reports a request outside the purchased text profile. No
supported request reached the synthetic upstream. Independent direct probes with
the exact OpenCode 1.19.5 binary and actual MCP source observed
`reasoning_effort: medium` and `max_tokens: 32000` for the managed model;
an explicit direct-profile limit produced 8192. Disabling the advertised reasoning
capability did not remove that effort field. These observed wire shapes reproduce
the previous allowlist incompatibility; the original CI request body was not
retained and is not reconstructed from those probes.

The correction admits only the reviewed `none`, `low`, `medium` and `high`
reasoning efforts and always normalizes accepted output controls to one
`max_completion_tokens`. Explicit smaller limits stay smaller, omitted limits
receive the purchased maximum, and excessive, noninteger, null or dual limits
fail before admission. Review found the null case independently: unmarshalling
JSON null into the old preinitialized bound retained that bound instead of
rejecting the supplied value.

Review also required checking the actual provider request after transformation.
The existing native transport fence now passes that request to the application
billing owner, which checks its JSON Chat shape, unencoded bounded body, exact
priced model and sole total-completion cap before durable dispatch or network
work. Successful validation restores the exact accepted bytes. It does not
renormalize a removed control, adopt an alias model or reopen the once-only
attempt claim. The architecture permission is restricted to `net/http` in the
existing native dispatch file; its neighboring core files remain restricted.

The pinned Desktop `76d2cdbdf9c1decbb4cebacb9915c6384ef6347d` independently
requires the final upstream to receive exactly one total-completion control on
every native call. The first managed request retains its selected 32000 bound;
ordinary and detached direct calls retain 8192. Financial, Usage, cancellation,
wallet and final SQL assertions are unchanged.

The fresh failure-only runtime diagnostic in the preceding CI run also failed
with `native_request_timeout` after one direct synthetic request. Its
unauthenticated control endpoints first responded with 401, then timed out while
both retained processes were present; cleanup confirmed their exit. No runtime
cause or repair is established. The updated Desktop diagnostic adds bounded
state/CPU/thread/wait observations for the exact process birth and owner, with
closed output vocabularies and no command names, PIDs or private text. These
snapshots describe the start of an HTTP observation and cannot qualify runtime
readiness or the paid journey.

The isolated Go 1.27.4 source projection passed 10 actual app test entrypoints
and three actual transport test entrypoints, including real loopback HTTP. The
normalization regression first failed on the prior source, then passed after the
correction. Production functions and test bodies were copied verbatim; only the
billing error sentinel and assertion dependency were supplied by a stdlib adapter.
These results establish the selected behavior, not whole-package compilation.
The actual app and standalone architecture attempts could not complete locally
because their dependency modules were absent; neither is reported as PASS.

Root and independent source reviews accepted the final eight code paths before
canonical formatting. The canonical `make GOTOOLCHAIN=local fmt fmt-check check-docs`
passed in 80.542 s with the pinned tools. Desktop passed 17 focused cases without
skips, genuine strict harness TS7, formatting, fast lint and the unchanged size
guard. Actual final-head full-package, architecture and complete joined financial
qualification remain mandatory; the preceding runtime failure is unresolved.

### Synthetic catalog and paid-term preflight

The joined fixture requires a complete local models.dev v2 catalog to establish
its synthetic tariff. A supplement only fills missing fields in the loaded
catalog. The embedded `gpt-5.1` record already supplies commercial token prices
and two service-tier rules, so the former supplement left a tariff that native
admission correctly refuses. The correction changes fixture input only; pricing
resolution, admission limits and final-dispatch validation retain their existing
production behavior.

The catalog regression exercises both configurations through the ordinary
catalog service and billing resolver. The joined scenario separately reads the
original paid terms from the SDK-created purchase and grant before Desktop
starts. It checks exact token prices, explicit free cache/output buckets, the
purchased exposure ceiling and the independent $3, $5 and $10 cost expectations.
These checks create no inference admission or financial effect. The complete
journey still owns the actual upstream, Usage, cancellation, exhaustion and final
SQL assertions.

The local diagnostic used actual repository catalog and pricing packages with
Go 1.27.4. It confirmed the embedded service-tier collision and the corrected
fixture's exact prices through catalog parsing, card resolution and production
cost calculation. It did not execute the full application or service lifecycle;
the new canonical regression and complete joined scenario remain required in CI.

Root and independent review accepted the fixture and workflow selector. Review
checked catalog precedence, explicit zero preservation, the group without price
cards, the separate catalog reader lifecycle and the original paid-term read.
No production admission or financial guard changed. Canonical service execution
is still required; source review does not establish that result.

### Native readiness failure diagnostics

| Observed boundary | Result on GetTok `50793f6350ccd7afcd177696db90f854aa218701` and Desktop `76d2cdbdf9c1decbb4cebacb9915c6384ef6347d` |
| --- | --- |
| Normal repository CI | [47655758873](https://github.com/get-tok/get-tok/actions/runs/47655758873) passed all eight jobs; the four auxiliary workflows also passed |
| Joined native workflow | [47655758829 / job 146101663228](https://github.com/get-tok/get-tok/actions/runs/47655758829/job/146101663228) failed after 318.95 s at `saved-team-first-launch` |
| Catalog and paid terms | The actual catalog regression passed in 0.23 s; the joined preflight passed against the original paid grant before Desktop started |
| Native launch and final wire | The lead reached `opencode_strict_launch_committed`; two actual upstream requests each carried the sole `max_completion_tokens` control with value 32000 |
| Secondary readiness | Both the managed and ordinary secondary attempts failed on `/session/status` with the existing 15-second timeout |
| Retained artifact | Artifact 15990528047, 25 entries, ZIP SHA256 `8e07b72db2ad429d24e5e6e8603e7b54b003a8edc56647406f90aad3f6b6a013` |

The main journey's post-failure control listener still answered unauthenticated
requests with 401. The separate failure-only diagnostic returned
`post_probe_authority_unavailable` after one direct synthetic upstream request.
In that diagnostic, the native process remained runnable with increasing CPU
ticks as control requests changed from 401 responses to timeouts; the custodian
remained idle, and cleanup confirmed both process identities had exited. These
observations come from different executions and do not establish a runtime cause.
The main journey stopped before its paid-turn, Usage, cancellation, exhaustion
and final SQL acceptance assertions.

The next workflow pins Desktop
`4465d8edf9bb539cc245f6eb3816c069baf93999`. It captures bounded launch observations
for the exact accepted run before cleanup, projects native lifecycle milestones
from fixture-owned logs, and retains authority exception phase and class only
when the complete diagnostic string matches the reviewed closed vocabulary.
Unknown or contaminated text cannot supply those enum fields. Private log text,
credentials, paths and headers are excluded from the new projections.

The harness records cleanup responsibility before each owned team launch, so an
accepted partial launch still reaches the existing team-stop cleanup. The change
adds failure evidence and corrects that cleanup path; it makes no runtime repair
claim. The runtime and engine pins, readiness requirements, request deadlines and
financial acceptance conditions are unchanged. GetTok's application, pricing and
financial source is unchanged in this follow-up.

The exact Desktop snapshot passed all 36 focused tests with zero skips on
Node 26.12.1 in 11.425 s (11.539 s for the command). Genuine strict native TS7
passed the complete E2E harness import graph. Fast lint, formatting and the
unchanged source-size guard passed. The canonical workspace typecheck was also
attempted: its first root TS7 process ended with SIGKILL after 49.377 s and emitted
no diagnostics. That attempt is interrupted, not a PASS; subsequent commands in
that typecheck chain did not run.

Root and independent review accepted the nine Desktop paths, including the
bounded nonblocking log reader, exact-run evidence filtering and partial-launch
cleanup. The workflow and operational reproduction command include the new
launch-diagnostic and lifecycle test files. The newly published source pair still
requires the complete native journey and all mandatory repository gates. Actual
Paddle sandbox and DeepInfra qualification remain NOT RUN / NOT QUALIFIED.

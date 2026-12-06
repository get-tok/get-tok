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

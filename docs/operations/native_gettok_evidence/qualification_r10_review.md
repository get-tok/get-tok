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
The Desktop revision still awaits its final commit pin, and actual CI execution
remains **PENDING**. These source and syntax rechecks do not claim a successful
GNOME, GetTok or Desktop journey.

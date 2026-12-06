# Independent R2 review: native authorization and managed recipients

Reviewer: payments lane, independent of the auth/key author. Review date: 2026-12-06. Baseline repository revision: `3cf5b613627c5e5ee793dd2871d2bd559d656252`. This is a static review of the exact working-tree files below, not a claim that full application generation or the joined browser/Desktop flow has passed. No files in the reviewed ownership lane were edited by the reviewer.

## Findings

| Invariant | Finding and impact | Proposed correction | Nearest recheck |
| --- | --- | --- | --- |
| Current paid-period holds must remain visible even with a queued renewal | **R2-01, P2:** `nativeClientResources.selected` chooses an active grant only when `EffectiveStatus` is active, otherwise the latest `StartsAt`. A held current period plus a future paid successor selects the future period, displaying pending renewal instead of the current hold and its usage. New inference remains denied, but authoritative current-period presentation is wrong. | Choose the unique interval containing database `now` before considering eligibility/status; retain its hold. Use the latest past or earliest future grant only when no period contains `now`. | Real status fixture with held current period, consumed usage and future successor: select current ID, retain used amount, show hold, report pending renewal and deny models. |
| A cancellation's exact effective date must come from the original purchase | **R2-02, P2:** `paidState` reads only state and successor existence, and `NativeSubscriptionView` has no cancellation-effective field. `cancel_scheduled` is visible but its actual boundary is unavailable to the shared card. | Include nullable `cancellationEffectiveAt` from the purchase joined through the selected paid cycle, without contacting the host or changing paid bounds. | Active → scheduled → canceled status cases retain original grant/usage and report the exact timestamp independently of current period end. |
| Exclusive authority deadlines must be checked after lock waits | **R2-03, P2 review gap:** auth-store `exchangeCode` and `lockGrant` use transaction-start `NOW()` predicates around `FOR UPDATE`. The code/recipient tests do not cover a lock wait crossing code or grant expiry. Current key admission rechecks expiry, which limits financial impact, but late code redemption can still publish a new token after its intended short deadline. | Lock the identity row, then compare its deadline with database wall time before consuming/publishing; preserve one-use and epoch checks. | A bounded concurrent expiry test for code redemption and recipient completion. Assert no new usable authority after the exclusive boundary, while an earlier committed grant remains independently readable according to its own policy. |

No confirmed P0/P1 account, application, payer or secret-isolation defect was found in the reviewed files. These P2 findings require owner disposition and focused rechecks before closing R2.

## Invariants examined

| Area | Source evidence and assessment |
| --- | --- |
| PKCE and browser approval | Fixed client/resource, canonical S256 challenge, verifier proof, exact IPv4-loopback callback/path/port, opaque state, short code and exact browser user/session binding. Browser callback carries code/state/issuer only. SQL atomically consumes the code. |
| Account/application isolation | Tokens select one original grant; grant checks include account, deployment epoch, resource, expiration and revocation. A historical recipient read requires same account, installation, client and resource. Request JSON never supplies browser payer identity. |
| Refresh/lost response | SQL replaces token hashes and increments revision. Consumed refresh cannot be retried for new tokens. Prior access hashes survive only in bounded withdrawal-only proofs. Fresh browser approval and exact recipient operation recovery remain distinct paths. |
| Pending recipient custody | Original secret and immutable request digest commit before native key creation. Completion rechecks the locked grant revision and exact binding/secret/key identity. Pending/revoking keys fail uncached primary authority checks. |
| Native key owner | Existing native user/group/subscription validators are reused. Recovery requires exact user, manager marker, group, subscription, billing mode and known key ID. Existing managed-key hiding applies. The bounded `gtkn:` marker remains a category; recipient/grant joins are authority. |
| Revocation races | Denial and durable retirement obligation commit before key deletion. Failed cleanup cannot reopen admission. Cleanup checks tombstoned rows for late key creation; exact credentials are retained for retry and historical usage. |
| Restore and stale cache | Every managed inference check reads primary key identity and original credential, active recipient/grant and external deployment epoch. A stale cached key ID cannot stand for another key. Actual rotation of the external epoch and complete deployment restore remain operational requirements. |
| Central identity parity | Browser approval and recipient creation/recovery use sensitive central access. Native status/inference use ordinary access. `CheckNativeSession` reuses the exact original session proof and current authority owner; refresh cannot renew human-proof age. Central/legacy transitions require new approval. |
| Local product reads | Status/models use native subscription/permission owners and primary payment state. They do not call the payment host or infer allowance from checkout. Incomplete usage reconciliation returns an error rather than invented zero analytics. |

The author reported focused PostgreSQL auth and central-parity tests passing. This review inspected those tests but did not independently rerun them. Full Wire generation remained resource-limited when this record was written; source inspection does not substitute for that gate.

## Reviewed source identities

Paths are relative to `backend/`; SHA-256 identifies the reviewed content.

| Path | SHA-256 |
| --- | --- |
| `internal/identity/native_client.go` | `3c8fecf6f7c6d846594e49ca240aff4444eb73975cb2c6a14e5056833a82dacd` |
| `internal/identity/postgres/native_client.go` | `a57d8cacd45c62c5798585338c9d47ec3d6f1dba5351d1b6006b3a0705919ca0` |
| `internal/identity/httpapi/native_client.go` | `e58065959753a976e2b7313fc48a70b44a3fe214ccb60b1c6c5d8649bf472560` |
| `internal/identity/central_native.go` | `8878978ec2202836ce9583330dd4418fa35c10a8f7c3df1009f8b35cf50a6dec` |
| `internal/apikey/native_client.go` | `cd073244e992afd439704df8c640e5ddd740f8c70630c3b8efb2633d9dcc4fbc` |
| `internal/app/native_client.go` | `684e68797c7ff26c3b6ba47a034c417db21d9b676bf52441a763ec884f52fac6` |
| `internal/app/native_client_resources.go` | `d4346e2f80cb0ad807c37547f8771597ff5e2fb3e3e2e0f054463badd881a59c` |
| `internal/config/native_client.go` | `314e3700b9394a0a641dfc69935efb4b478cca5ce5e0d7736add5fe4a55108a0` |
| `migrations/324_gettok_native_client.sql` | `0bb3cc82122ca27c1041f37653dfe13c814177e5c8c09cc7851c8db14381f048` |

## Owner correction and independent recheck

The reviewer inspected the corrected source and actual owner-run log on
2026-12-06. R2-03 is closed at its nearest SQL boundary: `lockAuthorization`,
code exchange and `lockGrant` compare exclusive retained deadlines with
`clock_timestamp()` after their final required locks. Grant/recipient writes
roll back on a late deadline. The actual PostgreSQL test waits for a real
blocking session, crosses the original deadline, releases it, and checks both
rejected authority and unchanged pending publication. All five lock-wait phases
(code, refresh, recipient-grant, recipient-binding, browser review) passed along
with the four existing auth/central scenarios in 19.674 seconds. The reviewer
read the test and verbatim `native-auth-r2-sql.log`; this was the owner's execution,
not a second independent run.

R2-01 and R2-02 source corrections are verified: interval containment is chosen
before readiness, overlapping current intervals fail explicitly, and cancellation
is read from the purchase joined through the exact selected cycle/grant/account.
The new real-read scenarios retain current usage with a future successor and
use a cancellation timestamp deliberately different from the paid end. Their
SQL execution remains pending: the observed `native-resources-r2-r9-sql.log`
failed during Ent compilation with `signal: killed`, before assertions. Neither
the reviewer nor the source fix labels that failed build a test pass.

| Corrected file | Recheck SHA-256 |
| --- | --- |
| `backend/internal/identity/native_client.go` | `47178cf65870e82afa36988696bda2f8d5bf5a39588223688c8f13d2ad98844d` |
| `backend/internal/identity/postgres/native_client.go` | `c056ae771d7234d6fd6e494dd0210be823cc7903b0ec91a84e523cc33c910474` |
| `backend/internal/identity/postgres/native_client_integration_test.go` | `2b839df5c3eb2f6bdce422e168fa7ab103089b8b4a39be4edec5718f20fc1011` |
| `backend/internal/app/native_client_resources.go` | `9978a0a5a0f37dfcc726115eea641cc6ff80e389651aa73cb09a9512a675eedf` |
| `backend/internal/app/native_client_resources_integration_test.go` | `13f553120a61904a7529d74684d7897a47998672b5e6286b357cc5dccc72834b` |

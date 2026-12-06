# R8: independent payment custody and restore review

Reviewer: native identity/client owner, independent of the payment implementation.
Review date: 2026-12-06. Exact working-tree and observed-log hashes are retained
under `R8` in `identity_review_manifest.json`. The GetTok base is
`3cf5b613627c5e5ee793dd2871d2bd559d656252`; the packed payment SDK source is
`83d8a68fb6b65d4f745368021a374b38e9c311e0`.

## Boundary and falsifiers

This round inspected the private SDK-to-Go transport, native evidence decoder,
SQL receipt/cycle owner, lifecycle observations, public SDK recovery adapter and
actual installed-consumer restoration scenario. It did not use its author's
native identity code as independent evidence. The full application and Desktop
journey remains a separate gate.

| Falsifier | Reviewed behavior and evidence |
| --- | --- |
| HTTP success acknowledges before native commit | `Receive` commits the exact receipt with its financial effect or retained hold before returning an ACK. The actual SDK scenario loses the first applied callback response after commit, observes a retry, and retains one effect. |
| A concurrent server or delivery revision replenishes a funded cycle | Receipt identity is separate from financial cycle identity. Aggregate/payer serialization, unique financial keys and immutable paid-term comparison preserve one grant. Eight concurrent deliveries use two real store instances. |
| An old refund erases usage or suspends an unrelated renewal | The original transaction's grant receives the hold. Its usage survives, a different renewal remains unheld, and later positive evidence consults retained adverse custody. |
| Cancellation or past-due observations create allowance | Lifecycle writes update the original purchase only. Stale versions cannot undo a newer cancellation, conflicting versions remain held, and the tests retain grant/order counts and consumed usage. |
| A catalog edit replaces a lost-response purchase | Both owners retain the original terms and request identity. The actual SDK scenario changes the host catalog and recovers the original purchase with one provider mutation. Native preparation also refuses a different purchase while an earlier paid cycle remains unexpired. |
| Consumer rollback is repaired through a new purchase or selective deletion | The test restores a complete native prepayment logical dump under stopped/drained SDK runtime and externally fenced native ingress. Public recovery scans, manifest comparison and original-message backfill recover the exact original cycle and checkpoint bytes. |
| Producer rollback resumes despite missing evidence claimed by native effects | The test recreates only its disposable producer database from a complete older dump, presents the intact native checkpoint manifest, observes a blocked consumer, and verifies resume refusal with no repeated provider mutation. |
| Source imports substitute for the installed consumer | The package test hides the author's distribution, installs the actual packed host and public vendored SDK archives, compiles strict declarations, and runs the actual restore scenario through that installation. |

## Observed execution

The reviewer read `gettok/validation/native-payments-service.log` and
`gettok/validation/native-payments-packed.log`. The former records eight native
financial tests and four calendar subcases passing against the complete migrated
PostgreSQL schema. The standalone bridge is explicitly skipped in that first
phase; the subsequent actual SDK/native-owner scenario runs and passes, including
complete consumer and producer restores.

The installed archive log records four tests passing with zero skips. These cover
the actual SDK/native restore scenario, exact digest/correlation transfer,
invalid ACK/digest refusal and private command scope/shape checks. These results
qualify the named native SQL and installed SDK boundaries. They do not establish
that Gin routing, generated application assembly, browser purchase, Electron
secure storage or actual OpenCode inference has passed.

## Findings and limits

No new blocking implementation defect was found in this pinned financial boundary.
The source and observed tests support commit-before-ACK, original financial cycle
identity, cycle-local adverse custody and fenced public recovery for these
synthetic complete-owner logical dumps. No source fix is requested by this round.

The restores do not qualify production PITR, WAL replay, HA failover or arbitrary
partial restores. An external deployment fence must remain in place while owners
are stopped, compared and reconciled; the sequential bridge control is not a
production deployment controller. Lost inference accounting and native identity
restore need their own owner evidence and cannot be inferred from payment replay.
New checkout remains restricted to the synthetic sandbox profile.

A rollback binary must understand native grant, authority and original-period
semantics. This financial restore test supplies no evidence that an older binary
is safe. Changes to the pinned files require a delta review; formatting changes
can be recorded separately without claiming another execution of the scenarios.

## R5/R10 follow-up: embedded callback routing, 2026-12-06

This follow-up preserves the financial and restore evidence above. Its separate
boundary is the production HTTP composition between the embedded frontend and
the private native evidence handler. The payment owner diagnosed and corrected
the routing; the root integration reviewer independently reviewed all three Go
files and accepted the scoped correction. The native identity owner authored the
browser precision change, which the payment owner independently reviewed. These
are engineering reviews, not formal GitHub approvals.

### Observed failure and concrete finding

[Native qualification job 145966154970](https://github.com/get-tok/get-tok/actions/runs/47612833078/job/145966154970)
ran GetTok `1bf482404ca4b48373235eeca9bde819f853765b` with Desktop
`cc9f9dcf8236cf2c0e162128bd7ca4bbcb1d1313`. The payment source/installed-consumer
gates, native client, exact application build and canonical Desktop build passed.
The dedicated Chromium 159.0.8154.6 probe observed an unsupported Ed25519 TLS
signature and zero POSTs, then a successful RSA-2048 popup with exactly one POST
and HTTP 200. This closes the observed synthetic certificate compatibility
boundary. The joined application subsequently failed after 95.53 seconds in
`native-fulfillment`; it did not reach Desktop authorization or inference.

The production `shouldBypassEmbeddedFrontend` predicate omitted the exact
`/internal/payments/evidence` path. Both `FrontendServer.Middleware()` and
`ServeEmbeddedFrontend()` use that predicate before their missing-file SPA
fallback. The fallback serves HTML and aborts Gin processing, so the registered
private receipt handler cannot receive that callback in an embedded build. The
earlier installed financial bridge does not compose this frontend middleware and
therefore cannot establish the missing routing guarantee.

The correction reserves that exact callback path. Other `/internal` paths retain
their previous behavior. The real `NativePaymentsHandler.Evidence` remains
responsible for the private bearer, contract version, bounded original bytes,
detached digest/correlation and native receipt. No SDK input, financial scope,
hold, deduplication or grant rule changes.

### Narrow runtime isolation and its limits

An owned local probe ran the unchanged built synthetic host, pinned public SDK
and a fresh PostgreSQL 18 cluster through `backend/tools/native-postgres.sh`.
It used the host's actual private purchase API and trusted only that fixture's
certificate for its real HTTPS confirmation POST. A private capture callback
checked the bearer and SHA-256 of the exact delivered bytes, then returned the
matching contract header and message/digest ACK. It did not run the native SQL
receiver or insert a grant.

The final probe exited successfully: purchase HTTP 200; confirmation HTTP 200;
SDK completion revision 2 with empty flags and the exact
`2026-12-01T00:00:00.000Z` to `2027-01-01T00:00:00.000Z` paid interval; public
purchase read reporting a completed transaction; and zero child error output.
This narrows the failure to application integration without claiming native
fulfillment, browser execution or production-provider qualification. No proposed
change to synthetic provider state timing was needed.

The retained scratch probe is `native-synthetic-host-probe.mjs`, SHA-256
`ea72f1df33b106ddbbf3a8acc3664a359a6793e8814863fa3c40ecfcf33dece3`.
Its final log `native-synthetic-host-probe-final.log` has SHA-256
`125b2d566ead0e2dfdd901f5618ed45e2c72ca1feb3be9bfd4a9766a70723b0b`.
The executed host source remains SHA-256
`1c377b17027cb183eb16d0f39c81246cd2f570c94388dd797ed4e670ff54f1fc`;
its generated `dist/test/synthetic-host.js` is
`5c2f6c2f70eb836a347d2f3c24ce937fce96094da92fa50b3c654492fe927fc0`.
The command was `GETTOK_POSTGRES_BIN=<PostgreSQL-18-bin>
backend/tools/native-postgres.sh node /native-gettok-work/native-synthetic-host-probe.mjs`
under Node 26.12.1. The launcher and probe stopped their own children and removed
only their new disposable state. The hashes identify local diagnostic evidence;
they are not a replacement for the required joined CI artifact.

### Recheck contract and reviewed source

The web-owner regression covers both embedded modes, unchanged raw POST bytes
and digest headers, and the unchanged fallback for another internal path.
`TestNativePaymentEvidenceEmbeddedRoutes` composes both modes with the actual
private handler: missing or browser authority must return 401 without reaching
the receipt port; the private service bearer must deliver exact bytes, digest and
decoded correlation and return the exact JSON receipt. Its explicit test receipt
port proves HTTP assembly only and performs no financial write. The workflow
selector includes that regression and the original complete journey:
`^TestNative(PaymentEvidenceEmbeddedRoutes|SubscriptionDesktopJourney)$`.

The browser now awaits the exact original checkout POST navigation response and
requires HTTP 200 before entering `native-fulfillment`. Popup/click and
response/click waits are joined, and diagnostics retain only the phase and numeric
confirmation status. Rendered `Active` remains mandatory. Previously, a returned
button click alone did not prove successful provider-event intake.

| Reviewed file | SHA-256 after canonical formatting |
| --- | --- |
| `backend/internal/web/embed_on.go` | `cc22856b6a4e9ed98b8b6c0a16d909ff2845531fd677bdcd35563218da627586` |
| `backend/internal/web/embed_on_test.go` | `1c2821d4e3b2f4340a0288d2a414d55400fce2342c2db56e4fe72702999cec93` |
| `backend/internal/app/native_subscription_scenario_integration_test.go` | `dfcafaabd76826580d2a081575817b937f8137a9a03fae2b01acbc79a0f4105a` |
| `frontend/scripts/test-native-purchase.mjs` | `46ba5fd16252d1aaa16836749ef3efa7620ce59128da404406d756eeb9da8e2f` |

Independent formatting review restored only the `nativeJoinedPublicSettings`
type/comment block to its position after `Receive` in memory. That reconstructed
the exact pre-format app-file SHA-256
`ba1eb46c580b9024f7438a5ee4c401829d4a9af1929b08241255088037ffbe0a`.
The formatter only placed that type before the methods; the other three hashes,
function bodies, SQL and assertions are unchanged. This adds no execution claim.

The Go source passes `gofmt` and whitespace checks. Local embedded compilation was
not run: dependency inspection stopped at the missing real
`backend/internal/web/dist` build input, and no replacement frontend was created.
The browser change passed syntax, targeted lint, formatting and whitespace checks.
**Routing source corrected and independently reviewed; actual embedded regression,
native fulfillment and complete joined exhaustion remain PENDING the next CI run.**
Real Paddle and DeepInfra remain **NOT RUN / NOT QUALIFIED**.

### Actual 4274 application recheck

The completed native job `145974534713` / run `47615483163` at GetTok
`4274c31c0c3e8fed2b0d4b9b409594465577916e` passed the payment source and packed
recovery stages, native-client qualification, Chromium TLS probe, normal app
fixture build and pinned Desktop build. The joined command then ran both embedded
receipt subcases and the real browser purchase.

Both receipt subcases reached the actual private handler, passed missing/browser
bearer rejection and exact original byte/digest/key checks, and returned HTTP 200.
Their final assertion failed because it compared the decoded public ACK with the
internal `NativeEvidenceReceipt`, whose `Disposition` and `UserID` deliberately
have `json:"-"` tags. This was a test expectation error. The correction decodes
the response into a string map and requires exactly `messageId` and `bodyDigest`;
it also rejects unexpected public fields. No handler, authentication, financial
effect or other test assertion changed. The independently reviewed app-test file
after `gofmt` is SHA-256
`70069b8ed2502fe27ac17d1851613bcc92b40019fffb97b7d36af80cdd7854b9`.
**The corrected standalone embedded regression still requires its actual rerun.**

The same command continued into `TestNativeSubscriptionDesktopJourney`. Its
failure was at `desktop.wait`, after the source-mandated browser success marker,
exact checkout POST 200 and rendered `Active`, the SQL lookup of the active
purchase's paid-cycle grant, and the original paid-identity capture. This directly
exercises signed SDK delivery through the normal embedded application to native
fulfillment. The subsequent Desktop child exited unsuccessfully after runtime
bootstrap, so the final native financial witness did not execute and complete
exhaustion remains unqualified. This closes the previous native-fulfillment
obstruction only;
the overall joined command remains **FAILED**, with Desktop diagnosis and the
complete journey recheck pending. No real Paddle or DeepInfra qualification is
claimed.


### Actual 328b handler result and additional legacy witness

Native run47619421754/job145986896134 on
`328b1e65fbfbe7a696e759810a2b16621f191b8c` passed both embedded-handler cases
with the exact public messageId/bodyDigest ACK. It also passed actual browser
checkout POST200, Active, durable paid-grant lookup and original financial
identity capture. Desktop then failed before runtime/keychain readiness, so
this result does not close actual inference, exhaustion or the final joined
financial assertions. All eight normal CI jobs passed on the same 328b revision.

The added populated-legacy test starts from real pre-324 embedded migrations
and committed ordinary wallet, key, Creative Studio, provider, plan, order,
consumed subscription, mixed Usage, billing and dedup rows. Production324/325
are applied and replayed. Complete row equality, both old ledgers, the entire
new SQL ledger including timestamps, opt-out defaults and ten empty native
custody tables protect ordinary behavior. A rolled-back ordinary monthly-window
update confirms the new paid-term guard does not lock legacy subscriptions.
Its reconstructed source was independently re-reviewed, including the restored
full-ledger replay assertion; actual Docker-backed execution awaits normal CI.
No migration or production financial code changed for this witness.

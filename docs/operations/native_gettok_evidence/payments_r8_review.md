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

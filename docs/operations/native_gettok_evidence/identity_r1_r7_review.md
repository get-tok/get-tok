# Native subscription review: Identity lane

Session date: 2026-12-06. Reviewer: `gettok_n0`. Source base and complete
working-tree content digests are recorded in `identity_review_manifest.json`.
This is an independent review of the root-owned financial and gateway changes.
The reviewer's own Identity implementation and central admission callback are
excluded from independent approval evidence; their executed tests are recorded
separately below.

## R1: ownership and change scope

**Falsifier:** an ordinary request enters a new financial ledger, a native
completion changes its payer or paid interval, a historical grant receives a
fresh monthly allowance, or unrelated legacy requests change their existing
reservation policy.

The source retains `SettlementStore.Apply` and its existing financial claim as
the sole settlement writer. Native admissions retain original custody and the
first measured command; recovery invokes that same settlement owner and the
existing usage repair boundary. It does not execute a model or collect payment.
The new native branch is selected by retained native attribution. Ordinary
fingerprints do not acquire a suffix when attribution is absent, and the new
snapshot field uses `omitempty` at the retained command boundary.

Purchased paid intervals and quota ceilings are immutable in the database.
The native monthly counter remains anchored to the exact purchased interval,
while existing daily and weekly normalization continues to constrain it.
Generic extension, reset, exhausted-chain revocation and chain shifting refuse
externally paid grants. Ordinary automatic funding skips those grants, and
an ordinary key pinned to one is refused before native execution. Accepted
native work settles against its retained grant even after renewal or retirement.

**Findings and disposition:** the earlier text/media cost-bound gap and the
missing unused-admission release were raised to the author. The reviewed source
now has the text-only media guard, durable transport dispatch marker and
SQL-conditional unsent release. Ownership and scope review found no further
competing ledger or universal reserve rewrite. This source conclusion does not
claim successful full-application compilation or joined Desktop execution.

## R7: bounded exposure and original-period settlement

**Falsifier:** concurrent keys exceed payer-wide accepted capacity; an exhausted
short window allows work; a late completion consumes a successor; uncovered
usage debits a positive wallet; retry or fallback causes multiple paid attempts;
or a lock wait admits work after its paid interval ends.

Admission counts accepted and held records across the payer under the payer
lock. Settlement partitions full measured actual cost into original purchased
coverage and operator coverage; the native branch does not mutate the wallet.
Original daily and weekly anchors retain historical covered usage, so a delayed
completion cannot reset or consume a newer short window. A cost beyond the
purchased ceiling retains the actual amount and holds future native purchases.

The price guard uses the existing calculator and rejects unpriced, variable,
context-tier, time-tier and non-token shapes. Its input-token bound remains an
explicit synthetic-route qualification assumption. This review does not qualify
an arbitrary production model from its name. Completion resolves its card through
the existing price owner after provider work; the selected synthetic route therefore
requires a fixed tariff until accepted work drains. Captured `PricingAt` chooses
a pricing instant and does not preserve a historical tariff version. The gateway checks price before
admission and dispatch, constrains messages to text/client tools, sets a finite
output maximum, requests stream usage, and applies a 120-second local deadline.
The request-scoped atomic fence precedes the durable marker and underlying HTTP
exchange. The native client refuses redirects and removes body replay. Group
fallback refuses a key with native attribution before changing its group or
funding. Uncertain dispatch retains capacity; only a conditional primary write
can release an unmeasured, never-dispatched admission.

**P1 found in the initial review:** `AdmitNativeUsage` sampled database time after the payer lock but
before taking subscription/application-grant/recipient/key locks. A grant lock
held across expiry could leave the query comparing against its old `$6` time
and recording that old instant as `AcceptedAt`. The author was notified with a
concrete falsifier: hold the app-grant lock, start a request near expiry, release
after expiry, and require no accepted row. The requested correction is a fresh
database observation after all authority locks, plus paid/native-grant expiry
rechecks before normalization and insertion. The source and PostgreSQL recheck below record closure.

**P1 found in the initial review: profile changes and retained expensive work.** The count
cap alone does not enforce the current profile's declared monetary envelope when
an earlier expired period has outstanding work with a higher cost ceiling. For
example, an old profile allowing one request with ceiling 100 can retain one
held request, while a later paid profile allowing 64 requests at 0.01 each can
admit 63 more. Its possible cost is 100.63 despite the new 0.64 envelope. New
purchase coexistence blocks unexpired grants, but does not drain old accepted
work. The author was asked to retain the count cap and also compare the sum of
all outstanding retained cost ceilings plus the new ceiling against the current
profile's numerical envelope under the same payer lock. This bounds operator
exposure without reserving customer funds, changing old attribution, or allowing
wallet fallback. The regression below exercises an old expensive request against a cheaper current profile.

## R7 closure recheck

The `R7_CLOSURE` manifest records the updated admission source and merged regression
file separately from the original review snapshot. The admission transaction
samples database time after the subscription, grant, recipient and key locks,
then rechecks both absolute deadlines before quota normalization or insertion.
The two real lock-wait subcases establish a waiting database session before
releasing the grant lock after each deadline. Both refuse admission and verify
that the payer has no accepted row.

The same payer lock now protects both the outstanding count and the sum of each
accepted or held request's retained maximum cost. PostgreSQL numeric arithmetic
compares that sum plus the proposed request against the current profile's total
exposure envelope. The regression retains an expired request with a 2 USD ceiling
and attempts work under a later 0.64 USD envelope. Admission fails until the
original request settles; then it succeeds. The original period records 0.25 USD,
the new period records zero usage, and the 100 USD wallet remains unchanged.

The author-run log `native-billing-sql-tests.log` was inspected together with the
production source and test assertions. It reports all nine SQL tests passing in
15.656 seconds, including both deadline cases and the changed-profile case. Both
P1 findings are closed for these reviewed boundaries. This recheck does not
claim a full repository build, browser execution, or production tariff
qualification.

## Publication source recheck

`R1_R7_PUBLICATION_RECHECK` preserves a separate final source snapshot beside the
original R1, R7 and closure hashes. Its production files match published GetTok
revision `6363f0eb8e437664144755179fe7937f63c2c20c`; its combined content digest is
`61b7b8f96b582423b1fd23d76de827dd87db2afffcafddd3e5db0c7d710ca2b3`.
The manifest defines the digest construction and lists every reviewed file hash.

The reviewer re-read the final admission, dispatch, settlement, recovery and
request-boundary source, together with the merged regression assertions. The
final admission still observes database wall-clock time after all authority
locks and checks both paid-period and application-grant deadlines. Its payer
lock still protects the outstanding request count and the numeric sum of retained
cost ceilings, including expensive work accepted under an expired profile.
Original-period settlement and recovery remain with the existing financial
owner, preserve the complete actual/customer/operator partition, and leave a
positive wallet untouched. Both R7 P1 findings remain closed at this boundary.

The final author-run log is retained at
`gettok/validation/native-billing-sql.log`, with SHA-256
`0c1016fed6bb4ba6985aa682f93987b2b5ad89d6e4309bdded4dd1514e4ceb9b`.
It reports **nine tests passing in 14.242 seconds**, including the two actual
authority-lock expiry subcases and the changed-profile retained-exposure case.
This recheck inspected that output and the production assertions; it did not
repeat the SQL command or replace the earlier 15.656-second review history.

The financial log does not qualify the pending status/retention or real API-key
owner integration tests. Normal generated Wire, the complete application build
and the actual GNOME/Desktop journey also remain pending at this source recheck.
The selected synthetic tariff must stay fixed until accepted work drains. The
reviewer's own central admission callback remains outside independent approval
evidence, as in the original scope statement.

## Executed Identity validation (self-validation, not independent review)

The production raw-SQL Identity files were tested against the complete real
migration set in a fresh PostgreSQL 18.1 cluster using
`backend/tools/native-postgres.sh`. The command selected the actual owning
`native_client.go` and `native_central.go` files with their integration tests,
avoiding an unrelated Ent compiler memory failure; it did not substitute
database behavior or skip a scenario.

```text
TestNativeCodeRefreshAndRevocation       PASS
TestNativeRecipientRecoveryAndRestore   PASS
TestNativeBrowserClaim                  PASS
TestNativeCentralAdmissionOwner         PASS
ok command-line-arguments 4.570s
```

The separate actual Identity core `TestNativeCentralProofParity` passed in
0.013s. It evaluates qualified continuity through `CentralFlow`, refuses old
sensitive proof before recipient recovery, preserves ordinary-only profile
refusal, and checks suspension, logout and a missing original session reference.
The PostgreSQL case covers a qualified positive decision, wrong owner, logout,
stale status, a newer lifecycle floor and terminal closure. Synthetic continuity
configuration exists only inside the test and does not qualify a deployed IdP.

Normal Wire generation was attempted with Go 1.27.4, serial execution,
`GOMEMLIMIT=384MiB` and `GOGC=20`. It exited with `signal: killed`; no generated
graph or whole-application build is claimed as passing. The real API-key owner
integration regression was added after discovering both the 32-character marker
limit and the existing owner-category check; its full Ent-backed execution is
pending a working compiler environment.

## Post-generator CI and cleanup delta

Normal CI on GetTok revision `aa91abc421fdc53381ff79f3fa492f721e959348`
completed the unfiltered `make test-integration` successfully in
[run 47603709090, job 145937467061](https://github.com/get-tok/get-tok/actions/runs/47603709090/job/145937467061).
The reviewer inspected the actual completed log: the application package passed
in 407.193 seconds, Identity PostgreSQL in 222.590 seconds, and the actual API-key
owner package in 40.086 seconds. The separate native completion/shared billing
race selection passed in 20.532 seconds. The retained independent status review
extract is `gettok/validation/native-auth-r2-ci-aa91.txt`. These results supersede
the pending normal integration validation at the earlier source snapshots, while
preserving those snapshots and their failed local compiler attempts. The actual
`native_subscriptions,embed` GNOME/Desktop journey is a separate pending gate.

The next working-tree cleanup changes exactly four deferred `Rollback` calls in
the root-owned admission source and its merged regression file to explicitly
discard cleanup errors. Independent comparison with the published revision
confirms that SQL, lock order, fresh deadline observations, retained monetary
exposure and assertions are unchanged. `R7_LINT_CLEANUP_RECHECK` records both
updated file hashes under content digest
`016d50ba0432063ee4bd61eb31d9b4400d431e47498e64eb9c03983f28912f9c`.
Both R7 findings remain closed at this source boundary; this cleanup delta has
not yet received its own published CI result. The reviewer's own Identity
implementation remains self-validation and is not counted as independent
approval.


## A12, successor and registered lifecycle witnesses

Continuation base: GetTok 328b1e65fbfbe7a696e759810a2b16621f191b8c.
The focused PostgreSQL TestNativeAuthorityRejectsForeignScopes executed six
subcases successfully in 1.233s. Wrong native client/resource code and refresh
redemption preserve the rightful operation; another application installation
or payer cannot reuse binding/history/publication/revocation authority, and
a store for another origin refuses the grant. Source SHA256
`671a9727741e4946de370148c5e6b966f1d13910076e2d39b458774140f7d688`
and observed transcript SHA256
`ec8ee3f597fc744dac0518b8c748b7d2bfa843d0a9ffb52a5199f6adcba7c1ac`
were recovered exactly after local workspace loss. The transcript comes from
actual prior tool output; an unretained shell exit is not claimed.

Additional source-reviewed scenarios use the actual existing application
owners: paid-successor handoff retains old-period usage, wallet and stable key
while rejecting early/stale admission; retained measured completion resumes
through the registered recovery worker after manager reconstruction; native
withdrawal survives physical key-deletion failure and resumes exact tombstone
cleanup. Late original recipient publication is allowed idempotently and cannot
move funding backward. Manager reconstruction is distinct from full process
restart. These new application scenarios await the existing normal integration
CI; resource-killed local compilation reached no test assertions.

The installed-client Go scenario separately joins the production HTTP routes
and actual PostgreSQL store to Desktop's installed public TypeScript package.
Only its browser/rate-limit adapters are deliberately outside that narrow
boundary. The complete joined application journey remains the authority for
normal startup, actual native browser authorization and Desktop/OpenCode work.
Final formatted hashes and independent reviews are in R10.finalPlanWitnesses;
the qualification record states each execution boundary explicitly.

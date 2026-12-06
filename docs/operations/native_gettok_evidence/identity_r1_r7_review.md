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

# Shared billing shadow implementation

## Scope and acceptance boundary

GetTok keeps native request settlement as the financial writer during shadow
operation. The new path records completed usage for a separately configured
provider projection. Admission, subscriptions, wallet debits, task reservations,
captures, releases, and Paddle mutations retain their existing owners.

Recording requires an explicit process switch and a server-owned per-key
binding. Delivery has a separate switch and server-side connection settings.
Defaults start no worker and send no provider requests. The broader provider
qualification and authority plan lives in Platform PR 76.

## Phase 1: preserve durable evidence

1. Decode PostgreSQL numeric properties with `UseNumber`.
2. Verify large integers, precise decimals, nested values, and ordinary counts.
3. Check replay age with current database time at the dispatch transition;
   a batch's original claim timestamp becomes stale during serial delivery.
4. Keep dispatch-started events outside automatic lease reclamation.
5. Hold expired events before network I/O and keep ambiguous retry disabled.

Acceptance: persisted quantities reach the sink unchanged, delayed events cannot
pass send admission outside their age bound, and stale workers cannot overwrite
a newer lease. The database clock is evaluated after acquiring the row lock.
Network arrival and provider processing may occur later; qualify a separate margin.

## Phase 2: bind authenticated payer scope

1. Add migration `323_gettok_shared_billing_shadow.sql`; preserve published SQL.
2. Store per-key payer, Merchant, Application, billing account, provider customer,
   provider connection, tenant, environment, mapping version, and explicit enrollment.
3. Resolve the payer from `UsageBillingCommand.UserID`; team traffic uses the
   owner. Preserve `ActorUserID` for attribution only.
4. Reject mismatched enrolled payers. Never derive account mappings from email,
   request-body identifiers, or client headers.
5. Leave absent or disabled bindings as intentionally unenrolled legacy traffic.
6. Freeze mapping version and values when accepting a completion durably.

The binding is a provider projection mapping, not another commercial registry or
ledger. Operators provision only references authorized by their Commerce setup.

## Phase 3: retain completion retries

Native completion tasks live in memory. A bare outbox callback could roll back
funding after a response was served without durable automatic recovery.

1. Stage the normalized command, mapping snapshot, schema version, and database
   recording time under `(request_id, api_key_id)` before financial application.
2. Matching retries load the accepted snapshot; conflicting identity or
   fingerprint fails without replacing it.
3. Use native settlement deduplication and payer locks unchanged.
4. In its transaction, commit funding, counters, provider usage outbox, and
   pending-command acknowledgement together.
5. On failure roll back those effects; retain the previously staged command.
6. An already settled financial identity clears only its redundant pending work.
   It does not backfill provider usage for historical requests.
7. Lease bounded recovery batches, fence failures by attempt, delay retries,
   and hold malformed or exhausted commands for explicit reconciliation.
8. Replay only the saved command; never repeat upstream model execution.

Durability starts when staging commits. A process failure before staging, or an
outage preventing the first database write, remains the native acceptance limit.
Retained financial receipts move from `settled` to `done` after idempotent
post-commit repair. Recovery invalidates payer balance and key rate caches,
requests auth-cache invalidation by payer/actor IDs, and repairs an existing
analysis row using its financial key, API key, and payer. A single SQL transaction
repairs raw amounts and affected dashboard/dimensional rollups. It owns the same
local aggregation slot and PostgreSQL advisory exclusion as scheduled, backfill,
and cleanup writers before reading raw usage. Missing analysis retries with
bounded backoff, then remains held. Notifications and provider activity remain
best effort; recovery does not replay their original in-memory callbacks.

Exhausted leases become held on the next claim even when a crash prevented the
previous failure update. Classification and new claims are bounded. Attempt and
financial/receipt phase fences protect newer state; a zero-row receipt
acknowledgement is an error.

## Phase 4: publish legacy observations

1. Derive stable event identity from Merchant/account, Application, request ID,
   API key, event name, and resource.
2. Copy mapping version, provider connection, model, measured quantities, and
   observed legacy funding amounts into immutable properties.
3. Name the timestamp as database completion-recording time.
4. Keep every provider request outside the financial transaction.
5. Check saved connection, tenant, and environment against the configured sink;
   hold mismatches instead of silently rerouting old events.
6. Use one bounded HTTP attempt. A matching publisher response does not prove
   downstream rating or settlement.

## Phase 5: register native lifecycle recovery

1. Register through the existing lifecycle manager, with defaults off.
2. When enabled, recover pending completions before optional dispatch.
3. Bound batch size, pass duration, and delay between passes.
4. Cancel and join at producer shutdown while PostgreSQL remains available.
5. Preserve pending/uncertain rows on shutdown timeout.
6. Emit fixed diagnostics without credentials or event payloads.

## Phase 6: verify host behavior

| Scenario | Required observation |
| --- | --- |
| Default configuration | No worker, mapping query, or provider call |
| Unenrolled key | Native settlement and no provider event |
| Enrolled personal/team key | Payer scope preserved; one charge and one event |
| Exact replay | No second financial effect or event |
| Conflicting replay | Error; accepted evidence unchanged |
| Binding changed after staging | Original mapping snapshot retained |
| Outbox failure | Funding/ack roll back; staged command remains |
| Restart recovery | Accepted command settles once |
| Historical settled request | No provider backfill |
| Invalid/exhausted work | Held for reconciliation |
| Wrong provider connection | Held without HTTP |
| Delayed batch item | Database deadline prevents stale dispatch |
| Lost provider acknowledgement | Held under original identity |

Use real disposable PostgreSQL migrations for atomicity and recovery, local HTTP
for provider contracts, focused race tests, configuration checks, architecture
checks, and existing native request/task suites. Local fixtures do not qualify
the external Flexprice/Paddle sandbox.

## Review sequence and estimates

Each round records findings, fixes, and affected validation in the PR review.

| Round | Focus | Completion criterion |
| --- | --- | --- |
| 1 | Ownership | One financial writer |
| 2 | Identity | Server payer and immutable mapping snapshot |
| 3 | Fidelity | Exact quantities and stable event ID |
| 4 | Atomicity | Funding/event/ack commit together |
| 5 | Recovery | Accepted commands survive failure and restart |
| 6 | Concurrency | Native dedup and lease fences |
| 7 | Uncertainty | No blind resend after dispatch |
| 8 | Lifecycle | Defaults off, bounded loop, cancellation/join |
| 9 | Fork/schema | Narrow reviewed paths and immutable history |
| 10 | Host E2E | Completion through PostgreSQL to local sink |

| Slice | Estimated handwritten LOC | Complexity | Confidence | Reliability target |
| --- | ---: | ---: | ---: | ---: |
| Numeric and age corrections | 100-180 | 4/10 | 9/10 | 9/10 |
| Bindings and completion queue | 320-520 | 7/10 | 8/10 | 9/10 |
| Lifecycle/configuration | 150-240 | 5/10 | 8/10 | 9/10 |
| Host transaction/recovery tests | 250-450 | 6/10 | 8/10 | 9/10 |

Production enablement still requires actual authorized mappings, explicit
connection configuration, and provider qualification. This implementation
installs no customer mapping rows, credentials, or production switches.

## Configuration and rollout

Aggregation owns one dedicated PostgreSQL advisory-lock connection while its
raw/rollup transaction uses another. Set `database.max_open_conns` to at least
two whenever scheduled aggregation, manual backfill, cleanup repair, or shared
recording is enabled; configuration rejects smaller enabled profiles. One is
accepted only when all of those capabilities are off. Before rollout, quiesce
older aggregation writers using Redis locks and upgrade them together: Redis
and PostgreSQL lock owners do not exclude each other across mixed versions.

Use the existing version-2 config loader and its normal environment interpolation.
The example is deliberately disabled and contains no real enrollment or secret.

```yaml
billing:
  shared_usage_shadow:
    enabled: false
    dispatch_enabled: false
    connection_ref: "gettok-shadow-v1"
    tenant_ref: "authorized-provider-tenant"
    environment_id: "dedicated-observation-environment"
    base_url: "https://billing.example/v1"
    api_key: "${SHARED_BILLING_SHADOW_API_KEY}"
```

1. Apply migration 323 through the native migrator. Binary rollback retains the
   new evidence tables and leaves published migrations unchanged.
2. Provision a dedicated non-billable observation environment and explicit
   customer projection. Verify no meter, invoice workflow, wallet debit, or
   payment automation can charge `gettok_legacy_usage_v1` in that scope.
3. Resolve authorized Merchant/Application/account references. Record a disabled
   binding for the real native key and payer, full provider scope, and revision;
   retain the provisioning decision in the deployment audit log.
4. Enable recording and enroll a small set of keys through versioned updates.
   Recording alone sends nothing. Compare receipts, native balances, counters,
   analysis, and outbox observations under normal and failed completion.
   The saved command freezes input and mapping, not a funding reservation;
   native settlement still reads current subscription/quota/plan state on retry.
5. Qualify the exact controlled provider build, downstream processing, ambiguous
   outcomes, and operational dashboards. Only then enable dispatch for the same
   immutable connection, tenant, and environment.
6. Stop enrollment before rollback. Disabling recording stops local recovery as
   well. Preserve pending commands, receipts, and uncertain sends; reconcile
   these before re-enabling. Never delete uncertainty as a retry strategy.

## Durable-state operations

| State | Meaning | Recovery |
| --- | --- | --- |
| completion `pending` | Accepted command without financial receipt | Bounded native settlement replay |
| completion `processing` | Financial recovery lease | Reclaim after expiry below attempt limit |
| completion `settled` | Funds/outbox receipt committed | Guarded cache/analysis repair; no new debit |
| completion `done` | Receipt reconciliation acknowledged | Retain exact duplicate result evidence |
| completion `held` | Automatic recovery exhausted/suspended | Review original command and receipt before transition |
| outbox `pending`/`retry` | Eligible immutable observation | Bounded send in original provider scope |
| outbox `in_progress` | Pre-dispatch lease | Reclaim after expiry; recheck age after row lock |
| outbox `dispatch_started` | Provider may have received the event | Reconcile original event; no automatic lease replay |
| outbox `delivered` | Matching publisher acceptance recorded | Independently verify downstream processing |
| outbox `held` | Ambiguous, expired, permanent, or exhausted | Resolve original provider scope before manual recovery |

No automatic retention deletion is installed for completion receipts or outbox
uncertainty. Bound initial enrollment and monitor table growth, oldest pending
age, attempts, held counts, and unreconciled publisher acceptances. An operator
editing UI, durable operator audit workflow, and managed-Commerce cutover remain
separate phases. Existing auth invalidation can fail silently and relies on
native expiry/outbox recovery; query-cache expiration also retains native rules.

## Review findings addressed

- Preserve JSON numbers above 2^53 and decimal precision during durable replay.
- Recheck database age after row-lock acquisition; use bigint microseconds and
  reject a positive horizon that cannot be represented.
- Stage immutable completion work before a financial rollback can lose it.
- Retain receipts for duplicate results and post-commit cache/analysis repair.
- Classify exhausted leases even when cancellation prevented failure updates.
- Check the affected-row fence before acknowledging repaired receipts.
- Share PostgreSQL exclusion before raw reads across repair and all aggregation
  writers, avoiding split Redis/database leases.

PR evidence must report results for the exact candidate head. Added acceptance
tests describe intended verification and are not themselves proof of a pass.

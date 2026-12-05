# Shared Billing Go Module

This directory is a separately versioned Go module. Its core contracts and Flexprice public-API client have no database access; the optional PostgreSQL outbox adapter uses a host-managed pool. The module has no Paddle SDK dependency and no imports from TokenRouter internals.

## Scope

- Read customer wallet balances and entitlement/grant projections.
- Ingest immutable usage events through the Flexprice public API.
- Preserve stable event identity across retries.
- Expose typed transport/API errors and stale-balance evidence.
- Keep commercial pricing, admission policy and task reservation decisions outside this transport module.

## Flexprice API contract used

The adapter uses the public API paths verified against the inspected Flexprice source:

- `GET /v1/customers/wallets?lookup_key=...&include_real_time_balance=true`
- `GET /v1/customers/external/{external_id}/entitlements?refresh_grants=true`
- `POST /v1/events`

Authentication uses `x-api-key`; an optional `X-Environment-ID` scopes the environment. The base URL must include `/v1`.


### Provider lifecycle boundary

This module does not initiate Paddle checkout, one-off charges, subscriptions or wallet top-ups. It uses only Flexprice's public read and usage-ingestion APIs and has no Paddle SDK dependency. In the audited Flexprice source, Paddle is not a checkout-capable gateway; its current payment adapter processes externally completed Paddle transactions through webhooks. The generic Flexprice pay-first wallet top-up is not a substitute for GetTok Commerce credits because it mutates a Flexprice-owned wallet. Any future Paddle one-off invoice flow must be separately qualified in the controlled provider build and must not create Flexprice-owned spendable credits, subscriptions or entitlements.

## Safety properties

- Wallet balance and entitlement reads are observations, **not atomic reservations**.
- Wallet data is fresh only when Flexprice explicitly returns `is_cached_fallback=false`. Missing or true means stale.
- Grant refresh is opt-in because it makes the entitlement read slower; it still does not reserve funds.
- Usage ingestion is asynchronous. HTTP 202 means accepted for processing, not aggregated or invoiced.
- The caller supplies a deterministic `EventID`. An ambiguous timeout/5xx outcome is held for reconciliation by default. It may be retried only with the exact same event ID and payload after provider-side deduplication is explicitly qualified for the exact endpoint and deployment.
- Usage event requests are capped at 1 MiB; the client deliberately performs one HTTP attempt and never retries financial or usage mutations itself.
- No fallback to a local GetTok commercial wallet is implemented here.

## Outbox delivery

The module exposes a bounded dispatcher and a PostgreSQL adapter. Explicit transient rejections are retried; ambiguous outcomes are held by default and become retryable only after the exact provider deduplication behavior and replay horizon are qualified:

- `sharedbilling/postgres.NewStore(*sql.DB)` binds a host-managed pool;
- `Store.InsertTx(ctx, tx, event)` inserts the immutable event inside a caller-owned transaction and rejects event-ID/payload conflicts. A host may include it in completion only after a permitted transaction seam and server-resolved Commerce mapping exist;
- `Store` implements `sharedbilling.OutboxStore`, using `FOR UPDATE SKIP LOCKED` claims and the attempt count as a fencing token;
- migration `322_gettok_shared_billing_usage_outbox.sql` creates the host-owned table and ready/lease indexes. The host still owns migration execution and application lifecycle.

The dispatcher:
- persists `dispatch_started` immediately before calling the provider; an expired `dispatch_started` row is never automatically reclaimed because the provider may have accepted the mutation before a worker crash or lost response. Operators reconcile or hold it; only pre-dispatch `in_progress` leases are automatically reclaimed;
- claims leased batches so multiple workers do not own the same row concurrently, and uses the attempt count as a fencing token for state updates;
- schedules confirmed transient failures with bounded exponential backoff and stable per-event jitter, so different events do not synchronize retry bursts and the same event/attempt gets the same delay across workers;
- marks confirmed 202 acceptance as delivered;
- retries explicitly rejected transient failures (for example, 429) without requiring provider deduplication;
- holds ambiguous outcomes by default. `AllowAmbiguousRetry` must be explicitly enabled only after verifying that Redis event-ID deduplication is enabled for the exact Flexprice endpoint/deployment, and only together with a positive `ProviderDeduplicationTTL` and `MaxDeliveryAge` strictly below that TTL; the dispatcher rejects a missing TTL, missing replay horizon, or horizon equal to/above the TTL before claiming work;
- moves permanent failures and exhausted retries to a held state;
- can hold events older than a configured `MaxDeliveryAge` before replay. This is a local replay-hold policy, not proof of a provider idempotency guarantee. Configure it only after qualifying the exact provider version/deployment; reconcile held rows rather than blindly replaying beyond the approved horizon;
- reclaims only expired pre-dispatch leases. Once a provider mutation may have started, the durable `dispatch_started` state blocks automatic replay after a crash or failed acknowledgement update; reconcile or hold that row explicitly.

### Flexprice replay boundary (audited source, not sandbox qualification)

At audited baseline `bfd81d7bc373b6b4fb25681df0a2b3b1973662e8`, revalidated against current public `main` `409ade1266dffecf172dcf47654554fb3b8dadad`, POST /v1/events returns HTTP 202 after publishing to the event pipeline. This is publisher acceptance, not a durable per-event processing receipt.

The Redis deduplication TTL defaults to 24 hours, but enablement is deployment-specific. In the Go configuration struct and `internal/config/config.yaml`, single-event meter usage defaults to `RedisDeduplicationEnabled=false`, while bulk meter usage defaults to true. The Helm chart's `internal/ee/infrastructure/helm/flexprice/values.yaml` sets `meterUsageTracking.redisDeduplicationEnabled=true`, but that chart also leaves the meter-usage consumer itself disabled by default. Therefore the effective setting depends on the deployment path and overrides: qualify the rendered ConfigMap and live service configuration for the exact provider deployment; do not infer it from Go defaults or Helm values alone. Both the single-event and bulk consumers fail open when Redis lock acquisition errors, so even enabled Redis deduplication is not a hard exactly-once fence during Redis outages. `MaxDeliveryAge` alone cannot make an ambiguous retry safe. Keep `AllowAmbiguousRetry` false unless the exact controlled provider deployment's effective single-event setting, Redis lock failure/outage behavior and invoice-creation `FINAL` aggregation are qualified; then configure a positive replay horizon below the actual TTL. Replay qualification must preserve the exact event ID and original timestamp and verify the actual deployment configuration, ClickHouse aggregation, entitlements, invoice result and post-insert side effects.

The PostgreSQL adapter returns both the immutable row creation timestamp
and the database claim timestamp to the dispatcher. Their difference enforces
the provider replay horizon without depending on worker-host clock
synchronization. Other `OutboxStore` implementations must provide equivalent
same-clock timestamps; when `MaxDeliveryAge` is enabled, missing or invalid
timestamps move the event to `held` for reconciliation rather than using a
worker-local clock. This allows the host to enforce the provider's
deduplication horizon even after a long worker outage. A zero
`MaxDeliveryAge` disables this protection; a host using a provider with
bounded deduplication must configure it explicitly.

The dispatcher does not own a database, scheduler, customer mapping or pricing policy. The host supplies the PostgreSQL `Store` (or another `OutboxStore` implementation), owns migration execution, and wires the worker into its lifecycle. No transaction-bound callback is currently wired from GetTok completion into this outbox: the upstream-owned settlement/completion files are protected by the fork-boundary inventory and were restored after an attempted seam failed that check. The host also has no authoritative Commerce billing-account mapping. Therefore no live completion currently inserts or delivers a shared-billing event; the adapter and migration are qualified independently, not an end-to-end host transaction.

## Stable usage identity

`sharedbilling.StableUsageEventID(accountID, productID, requestID, eventName, resourceID)` derives a stable 47-character event ID using length-prefixed dimensions and the current schema version. Identifiers must be canonical (nonempty, no surrounding whitespace or NUL). The caller must include the server-resolved billing account, product, request, meter event name and resource dimensions. The same execution retry must reuse the same ID and immutable event body.

The durable outbox envelope carries an explicit `schema_version` and stable JSON field names. The module rejects unsupported versions rather than silently decoding a future payload with changed semantics. Increment the schema version and event-ID domain prefix together when a new incompatible payload contract is introduced.

## Not yet decided

This module does not choose:

- exact provider-side rating compatibility with GetTok Commerce-owned customer pricing;
- the parallel-spend policy (bounded exposure vs an atomic reservation);
- shared-wallet and payer scope;
- stale/unavailable Flexprice behavior;
- refund/chargeback credit policy.

Do not wire the read projection as strict per-request spend authorization until the owner selects and qualifies the reservation/exposure policy. The module is transport and contract infrastructure, not a second billing engine.

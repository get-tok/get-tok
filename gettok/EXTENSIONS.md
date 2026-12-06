# GetTok product extensions

Use the upstream configuration and plugin host before adding a source patch.
The GetTok fork owns integration policy; TokenRouter owns its gateway, financial
state, account IDs, and native provider lifecycle.

| Requirement | Preferred extension | Boundary |
| --- | --- | --- |
| Site branding, theme, documentation link, standard providers | Existing admin/site settings and deployment configuration | Keep Go module and native Vue shell intact; GetTok supplies product display defaults |
| Independent user or admin page | TokenRouter Web SDK with declared manifest page/menu | Public SDK components and HostApi; no imports of private Vue components |
| Scheduled reports, independently scoped API | Go SDK HTTPPlugin/TaskPlugin | Use declared permissions, Caller and scoped KV |
| Wallet/subscription contribution | Go SDK Wallet/Subscriptions capability | Stable idempotency keys; preserve native financial ledger and limits |
| External payment provider, verified webhook, refund/order lifecycle | Existing native payment provider interfaces or explicit external adapter | Verify provider events; one financial effect owner; do not duplicate ledger or issue unscoped credentials |
| Shared Identity | Native integration in identity/app/provider/PostgreSQL and browser session modules | No optional plugin can issue or bypass central sessions or authorization |
| Shared billing observation | Local shared-billing module, native settlement journal and app lifecycle | Native settlement remains the financial writer; explicit server mappings and default-off recording/delivery |
| Native Desktop subscription | Native Identity/API-key flow, existing subscription settlement, and a GetTok-owned Payments SDK host | Browser-approved application grants; one paid-cycle allowance; no wallet fallback; payment host stays outside inference |

## Configure and ship an optional extension

1. Read the pinned upstream [quick start](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/guides/plugins/quick_start.md), [SDK reference](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/guides/plugins/sdk_reference.md), and [manifest/transport contract](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/interfaces/plugin_contracts.md). Use the existing Go and Web SDKs rather than defining another manifest or host.
2. Keep extension implementation in its own directory/repository and pin the host/SDK compatibility range. Declare only capabilities the feature needs. Use the existing Vue runtime, host controls, theme tokens and page contribution API.
3. Build and test the package with the SDK. Publish an immutable package with digests and use a signed custom index with a pinned public key. Store installation credentials via the host's encrypted configuration; never commit secrets, private signing keys, cookies, or production data.
4. Install disabled, review granted permissions and limits, configure, and then enable. Verify health, user/admin role separation, update, disable, restart and rollback using the native plugin host. Plugins are administrator-trusted code, not an OS sandbox; use deployment isolation for untrusted workloads.
5. Keep host-native data and plugin KV forward-compatible. Code rollback does not roll back wallet credit, subscription grants, or external payment effects. Reconcile any uncertain result using the original business identifier and idempotency key.

The existing upstream deployment settings remain authoritative. Native Desktop
subscriptions use the narrow contracts and qualification boundary documented
below; other shared payment integrations require their own provider contract.

## Product changes and upstream guard

- See [thin-fork plan](THIN_FORK_PLAN.md) and [upstream protocol](UPSTREAM.md).
  The [shared billing plan](SHARED_BILLING_PLAN.md) documents the narrowly
  reviewed native transaction participation, recovery, and enablement gates.
- `fork-boundary.json` records exact committed paths changed relative to the
  pinned upstream commit. `python3 gettok/check_fork.py` checks ancestry and
  inventory. `--previous <product-main-sha>` also freezes published product
  migrations from that revision. Run the checker on the committed candidate;
  it intentionally ignores uncommitted working-tree changes.
- To add/remove a boundary path, edit the reviewed inventory in the same PR.
  Review why a shared source file cannot be avoided; do not regenerate the
  inventory as blanket authorization. An upstream sync updates the pinned
  ancestor only after the real merge and a two-sided semantic review.
- Keep the original Identity migrations immutable. Future fork SQL uses
  `NNN_gettok_<description>.sql`, with the next suitable three-digit prefix
  at creation and explicit dependency-order review. Numeric prefixes may
  overlap with later upstream files; the runner's full filenames are unique.
  Revisit numbering before reaching the three-digit limit. Do not add a
  second migrator or reuse previously published names.
- Use site settings for operator-specific branding. The GetTok product defaults,
  bundled mark, footer and public links are the small reviewed fork exception.
  For central browser sessions use the native BFF; external
  embedded pages cannot assume a bearer token is available. Never pass
  opaque cookies, CSRF proofs or provider credentials in a URL.

### Product branding

GetTok is the product name in the web shell, default site settings, translated
copy, email sender fallback, browser metadata, passkey and TOTP enrollment
labels, and newly generated payment subjects. The bundled G mark and footer
link identify this fork; configurable site names and logos still take
precedence for the operator-facing shell.

The `321_gettok_product_brand.sql` upgrade replaces exact old product defaults
in the named settings and grouped localized display fields. It preserves custom
text, review status, existing migration history, and financial records.
Changed localized fields advance the edit revision. Reapplying the migration
does not change an already converted field.

Keep source attribution, licenses, original SDK/import paths, API routes,
client provider IDs, environment variables, database/service names, cache keys
and upstream-provider names intact. The upstream release installer and images
are not GetTok distribution artifacts; build the fork from source until a
separate product release is published. Do not relabel upstream telemetry or
legal notices as GetTok services.

### Central authentication at the plugin boundary

The native app composition owns additional credential detection and caller-grant
assurance. Public contributions with an explicit central proof use the existing
panel verifier; the plugin never receives that proof or the browser cookie.
The upstream `usage.self` query currently includes owned-team usage, so central
sessions require organizational assurance before obtaining a caller grant for
an installation with this capability. Administrator-approved broad permissions
are a separate trusted-plugin contract; do not treat them as user grants.

### Native Desktop subscriptions

[Native subscription scope](NATIVE_SUBSCRIPTIONS.md) records the accepted plan,
source revisions, owner matrix and reasons for each new durable record. The
[operations guide](../docs/operations/native_gettok_subscriptions.md) defines
default-off activation, recovery, drain and compatible rollback. These changes
extend the existing Identity, API-key, subscription, settlement and Usage owners.
An optional plugin cannot enforce native credential revocation or atomically
settle an admitted request against its original paid period.

`integrations/native-client` owns the small OpenAPI contract and generated typed
client consumed by Desktop. `integrations/payments-host` uses the pinned public
Payments SDK packages for Paddle mutations, verified evidence and delivery.
Foundation is development tooling for both boundaries. The Go payment facade
uses the host's versioned contract; no Node process participates in inference.
The public native API never returns another recipient's secret or delegates
allowance decisions to Desktop.

The fork inventory separately records native authority, payment custody,
subscription settlement, frontend integration, generated schema/client output,
and the focused tests and operations documentation. Existing generic settlement,
wallet and subscription paths retain their owners. Only native paid cycles use
the additional bounded-admission policy, original-period settlement and explicit
operator-covered excess. Published migrations remain immutable; migrations 324
and 325 add the native records through the existing migration runner.

The first qualification profile is synthetic USD, one recurring quantity and a
fixed text-model tariff. Its purchased input/output bounds and accepted-work
limit must match the actual runtime. Keep that tariff fixed until accepted work
has drained. Unsupported pricing, runtime and commercial combinations remain
unqualified, and the feature is disabled by default.

### Homepage hero artwork

The hero uses the upstream Vue Bits [Light Tunnel](https://vue-bits.dev/backgrounds/light-tunnel) component from [commit 2c2abc6](https://github.com/DavidHDev/vue-bits/tree/2c2abc6e78f3e98df22e62e99e04d1be8cbdcb16). Its separately licensed source stays in `frontend/src/views/home/vendor/LightTunnel.vue` and its original notice is shipped with the built frontend in `licenses/LICENSE.vue-bits-light-tunnel.txt`. Only a source and license header is added to the upstream component. The wrapper selects the shared theme, bounds pixel density and preserves a CSS fallback without WebGL2. The pinned implementation uses native WebGL2; no new npm dependencies are required. The temporary public counters remain disabled independently of the hero.

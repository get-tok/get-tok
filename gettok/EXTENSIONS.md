# GetTok product extensions

Use the upstream configuration and plugin host before adding a source patch.
The GetTok fork owns integration policy; TokenRouter owns its gateway, financial
state, account IDs, and native provider lifecycle.

| Requirement | Preferred extension | Boundary |
| --- | --- | --- |
| Site branding, theme, documentation link, standard providers | Existing admin/site settings and deployment configuration | Keep Go module, native Vue shell and upstream defaults intact |
| Independent user or admin page | TokenRouter Web SDK with declared manifest page/menu | Public SDK components and HostApi; no imports of private Vue components |
| Scheduled reports, independently scoped API | Go SDK HTTPPlugin/TaskPlugin | Use declared permissions, Caller and scoped KV |
| Wallet/subscription contribution | Go SDK Wallet/Subscriptions capability | Stable idempotency keys; preserve native financial ledger and limits |
| External payment provider, verified webhook, refund/order lifecycle | Existing native payment provider interfaces or explicit external adapter | Verify provider events; one financial effect owner; do not duplicate ledger or issue unscoped credentials |
| Shared Identity | Native integration in identity/app/provider/PostgreSQL and browser session modules | No optional plugin can issue or bypass central sessions or authorization |

## Configure and ship an optional extension

1. Read the pinned upstream [quick start](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/guides/plugins/quick_start.md), [SDK reference](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/guides/plugins/sdk_reference.md), and [manifest/transport contract](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/interfaces/plugin_contracts.md). Use the existing Go and Web SDKs rather than defining another manifest or host.
2. Keep extension implementation in its own directory/repository and pin the host/SDK compatibility range. Declare only capabilities the feature needs. Use the existing Vue runtime, host controls, theme tokens and page contribution API.
3. Build and test the package with the SDK. Publish an immutable package with digests and use a signed custom index with a pinned public key. Store installation credentials via the host's encrypted configuration; never commit secrets, private signing keys, cookies, or production data.
4. Install disabled, review granted permissions and limits, configure, and then enable. Verify health, user/admin role separation, update, disable, restart and rollback using the native plugin host. Plugins are administrator-trusted code, not an OS sandbox; use deployment isolation for untrusted workloads.
5. Keep host-native data and plugin KV forward-compatible. Code rollback does not roll back wallet credit, subscription grants, or external payment effects. Reconcile any uncertain result using the original business identifier and idempotency key.

No product-specific feature is added by this guide. The existing upstream
deployment settings remain authoritative. Shared Payments requires a separate
approved provider contract before adding an adapter.

## Product changes and upstream guard

- See [thin-fork plan](THIN_FORK_PLAN.md) and [upstream protocol](UPSTREAM.md).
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
- For branding use current site settings instead of changing dozens of
  components. For central browser sessions use the native BFF; external
  embedded pages cannot assume a bearer token is available. Never pass
  opaque cookies, CSRF proofs or provider credentials in a URL.

### Central authentication at the plugin boundary

The native app composition owns additional credential detection and caller-grant
assurance. Public contributions with an explicit central proof use the existing
panel verifier; the plugin never receives that proof or the browser cookie.
The upstream `usage.self` query currently includes owned-team usage, so central
sessions require organizational assurance before obtaining a caller grant for
an installation with this capability. Administrator-approved broad permissions
are a separate trusted-plugin contract; do not treat them as user grants.

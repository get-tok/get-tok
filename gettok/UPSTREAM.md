# Maintaining GetTok as a thin TokenRouter fork

Status: proposed maintenance policy; the upstream sync candidate requires native validation before merge. This document does not authorize a framework migration, new plugin runtime, or security-policy changes.

## Ownership and integration

- Upstream: https://github.com/TokenFlux/TokenRouter (main). Product: https://github.com/get-tok/get-tok (main).
- Keep TokenRouter gateway, model protocols, pricing, accounting, provider lifecycle and native domain contracts upstream-owned. Do not rename the Go module or mass-format upstream files.
- Prefer upstream configuration for branding, deployment and standard login providers; keep the existing Go/Vue/TypeScript stack.
- Use the existing TokenRouter plugin SDK for independent pages, admin tools, scheduled tasks, permission-scoped user/usage queries, and suitable wallet/subscription contributions. The host runs trusted plugins, not an OS security sandbox. Do not put primary login, session admission, central proof, account closure, revocation or machine-credential policy into an optional plugin.
- For shared Identity, keep typed, explicit adapters and their tests in the existing domain/adapter packages; keep the composition hooks, auth/session enforcement and authorization invariants native. Consolidate fork-only transport and UI code into narrow, clearly named packages as useful; do not create import cycles, duplicate stores, or a second framework. Preserve the sticky central_managed fence, local user IDs, mixed-credential rejection, bounded sessions, CSRF/Origin, NATS inbox and acknowledgement ordering, and product-level ownership.
- For shared Payments, first evaluate the official SDK and native payment provider interfaces against verified events, order lifecycle, refund, currency, subscription, and idempotency requirements. A plugin can use permitted wallet/subscription APIs, but is not a complete payment-order/refund API. Prefer a narrow provider adapter or external integration when required; keep one financial authority per effect and avoid dual writes. Use stable event IDs and reconciliation. Do not replace the existing accounting model or expose bearer credentials in URLs.
- Keep fork-specific docs, release configuration, tests and extensions in distinct named files. Keep source changes at real integration boundaries; do not insert generic extension hooks into every upstream module. Native source annotations and explicit architecture permissions should remain narrow.

## Update protocol

1. Fetch both remotes and pin the current product and upstream SHAs. Inspect changes from the common ancestor in both directions, including renames/deletions, migration names and new entry points that can bypass existing guards.
2. Create a sync branch from product main; perform a real three-way merge of the selected upstream SHA (no force-push, no blanket ours/theirs, no rebase of published main). Open a draft PR. Keep upstream ancestry: use a merge commit when integrating this PR, not squash or rebase. Record both SHAs and the conflict ledger.
3. Resolve source-level changes first. Preserve both sides' behavior; regenerate Ent and Wire via the repository's native `make -C backend generate` and compare generated output, rather than treating generated diffs as source. Reconcile the native Go module graph and go.sum for backend and plugin-sdk/go with the pinned Go toolchain. Keep existing frontend manifests and frozen lockfile unless an actual upstream change requires reconciliation; no independent stack upgrades.
4. Run the standard CI and shared Identity native E2E. Inspect the exact head's checks and obtain independent review. Queued, skipped, or cancelled is not PASS. No main merge until verified. Run resulting-main checks after merge.
5. Keep a short change inventory: fork-only paths, existing upstream files changed by product, invariants, owners and verification commands. Prefer small forward-only PRs for isolation work. Use rerere locally only as a reviewed resolution cache, not automatic authorization. Periodically measure the number of hand-maintained shared files and repeated conflict hunks; remove obsolete patches when upstream supports the behavior.
6. Treat upstream additions in auth-adjacent routes, plugin host calls, payments, usage, caching and API/MCP credentials as semantic review targets even when Git applies them cleanly.

## Current sync checkpoint (2026-11-29)

- Merge base: `4ced45bb1854eb3296015fb4b092b64a8c263b46`.
- Product main: `e1a791f55c7450ca2b439188a5be906bcd80fc83` (PR #1, shared Identity).
- Upstream main: `9e84a29657efa8f75500dc45b6e71010db089b8d` (220 upstream commits, 5 product commits since common ancestor).
- Complete Git trees: 161 product paths changed (58 added, 103 modified), 1,622 upstream paths changed; 14 same-path overlaps, of which one is identical and 13 diverge. Same-path divergence is not a count of actual Git conflict markers.
- Resolve generated Ent/Wire against the merged source and verify native regeneration. Preserve TokenRouter plugin SDK v0.2.2 and upstream telemetry changes; retain the Identity contract pin, Connect and NATS dependencies. Check go.sum with native module tools.
- Preserve both usage handler contributions: upstream diagnostics and product personal/organizational access scopes. Preserve architecture dependency restrictions and localized errors. In HTTP docs retain upstream disabled-public-groups behavior while documenting central-cookie authentication.

### Migration safety

Both sides added different filenames numbered 317, 318, and 319. The current runner tracks the full filename and trimmed-content SHA-256, not only the numeric prefix. Preserve the seven new files (three Identity, four upstream), including the original names and contents of already published Identity migrations. Do not renumber, delete, rewrite their checksums, or run both renamed copies. Validate the actual migration ordering and Atlas baseline metadata on a clean database and an upgrade from current GetTok and upstream-only databases. Backup/restore must preserve session/binding/fence/inbox state and reconcile NATS durable checkpoints before accepting traffic. Future product migration names use the existing numeric filename convention with a unique GetTok marker: `NNN_gettok_<description>.sql`. Select the prefix at creation and verify dependencies and ordering; do not rename existing migrations. The fork boundary guard checks full names and immutability. The real PostgreSQL upgrade tests remain required.

### Required evidence before integration

- Native generation and dependency graph consistency; backend build, architecture/lint, unit and PostgreSQL integration tests; frontend frozen install, lint/typecheck, tests and production build; plugin SDK protocol checks and plugin smoke.
- Clean install and both upgrade paths: old GetTok with applied Identity 317–319 and representative user/key/usage/balance/subscription rows; TokenRouter-only database with upstream migrations. Check checksums, both schemas, row/ID preservation, restart idempotency, and legacy behavior with central disabled.
- Real browser Identity login, legacy login, account binding, CSRF/mixed credentials, revocation/closure, NATS redelivery/ACK loss, cross-account and personal/organization authorization; gateway API keys and MCP credentials stay separate. Re-run native shared Identity workflow against the exact pinned authority producer.
- Upstream gateway streaming/conversion, new usage protocol diagnostics and ops status, pricing/settlement and payments regression. No loss of upstream behavior or duplicated financial effects.
- Additional audit of plugin route grants, new authenticated routes, and external embedded payment pages when central auth has no Bearer token.

### Product maintenance tools

See [THIN_FORK_PLAN.md](THIN_FORK_PLAN.md) for scope and [EXTENSIONS.md](EXTENSIONS.md) for configuration, plugin adoption, and the boundary checker. The inventory is relative to the pinned upstream ancestor, not a moving remote branch. The checker verifies committed paths, not the semantic correctness of each change. Changes to the inventory and anchor require code review.

### References

- [Upstream plugin architecture](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/architecture/plugin_system.md)
- [Plugin contracts](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/interfaces/plugin_contracts.md)
- [Plugin SDK](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/guides/plugins/sdk_reference.md)
- [Native payment integration](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/guides/payments/admin_integration_api.md)
- [Migration runner](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/backend/internal/infra/postgres/migrations_runner.go)
- [Shared Identity deployment](../docs/operations/shared_identity_deployment.md)

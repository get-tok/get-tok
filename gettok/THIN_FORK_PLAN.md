# GetTok thin fork: modularity and upstream compatibility

**Scope lock — 2026-11-29.** Implement within existing draft PR #2, after the two-parent upstream merge. Preserve the current product/authority contract, public Go/Vue interfaces, and database histories. No new payment provider, product feature, generic plugin framework, stack migration, domain rewrite, repository split, or broad formatting. New business capabilities are outside this PR. The existing TokenRouter SDK is the extension mechanism, not a competing Get Modular runtime.

## Current evidence and acceptance

- Upstream anchor: `9e84a29657efa8f75500dc45b6e71010db089b8d`; initial product main: `e1a791f55c7450ca2b439188a5be906bcd80fc83`; integration candidate: `dc51473a92db12a4d28f34e7274f7f85be682d45`.
- The previous ordinary CI and security checks passed; native Identity failed before provider startup due to missing Wire tool graph dependency `github.com/pmezard/go-difflib`. Restore the pinned dependency and checksums from product main, retaining upstream toolchain and SDK version.
- A candidate, a static check, or skipped job is not a native PASS. Use exact final head, independent review, and merge commit (never squash away upstream ancestry). Fix actionable findings within scope. Main must remain unchanged until gates pass.

## Architecture (dependency direction)

1. **TokenRouter core:** owns domain and persistence contracts for gateway, accounts, payments, billing, usage, and product authorization. Keep existing architecture tests, local user IDs, and one source of truth per business effect.
2. **Mandatory native integration:** Identity ports and policies inside existing identity domain; transport and storage in provider/PostgreSQL adapters; explicit assembly in app; browser session policy below Pinia orchestration. Keep security checks in the native path even if central provider is disabled; no dynamically loaded enforcement, no bypass on outages, no duplicate session state.
3. **Optional extensions:** consume the upstream Go/Web Plugin SDK, manifests, permission-scoped host APIs, lifecycle and install/rollback. Independent pages, tasks, reports, limited wallet/subscription contributions. No new sample plugin with invented requirements. Native provider adapter/external service for capabilities not in SDK (verified payment order/refund/settlement); never use broad admin credentials as a substitute for a scoped capability. Plugin execution is trusted, not sandboxed.
4. **Product boundary:** `gettok/` owns maintenance instructions, compatibility inventory, scripts and documentation. Existing source paths remain where the upstream architecture places them; avoid package reshuffling just for a prettier directory. New product source must have a named owner and a real composition boundary.

## Work items

| Item | Deliverable | Estimate (new/changed LOC) | Gate |
| --- | --- | ---: | --- |
| A | Fix generator module graph and reconcile both trees; regenerate using native tools, check no source/generated drift | 5–30 | Wire and Ent compare, full build |
| B | Extract central browser session validation/continuity/legacy fallback from shared store into its own module; keep the single Pinia state owner and generation ordering; reuse transport adapter | 100–250 | existing auth/race/CSRF tests plus focused policy tests |
| C | Consolidate GetTok-owned route assurance classification and other duplicated native integration wiring only where it is truly duplicate and tests prove equivalence; keep dependency direction and no new generic runtime | 50–200 | Go architecture checks, explicit route-policy tests |
| D | Add machine-readable exact upstream delta inventory and a small offline Git-based guard: report changed shared/new paths, reject unreviewed additions to the boundary and changed published migration bytes; audit stale entries; no network in checker | 150–300 | self-tests with real temporary Git repositories, CI exact head |
| E | Preserve migration names 317–319; reserve future names `NNN_gettok_<description>.sql` with unique full names and explicit ordering review. Never reuse or rename published migrations. Validate clean/upstream-only/product-only histories and unchanged ledger, balances, identifiers, fences, inbox; no second migrator | 100–250 | real PostgreSQL migration tests and restart replay |
| F | Product configuration/plugin adoption guide: configure branding, supported OAuth settings, signed custom plugin catalog, scoped host permissions, pinned versions, deploy/rollback and payment adapter decision criteria; no secrets in Git | 70–150 | inspect SDK/API references, docs checks |
| G | Integrate guard into a fork-owned workflow; verify ancestry and migration tests; ordinary + native Identity + plugin checks; review exact head and merge with ancestry preserved | 40–120 | all required evidence and independent review |

Target: reduce the amount of product logic inside shared files, not move code arbitrarily to hit a LOC quota. Shared-file count may stay constant when a small required adapter remains; track handwritten changes separately from generated files, tests and docs. Estimates are not promises. Complexity 6/10, target maintainability 9/10, confidence 7/10 before native evidence.

## Seven critical review passes (plan refinement)

1. **Scope and baseline:** keep PR #2 instead of creating overlapping migrations or changing main; preserve upstream SHA and ancestry; do not implement unrelated payments/branding features.
2. **Dependency direction:** native policies/ports are not runtime plugins; no core dependency on Pinia, HTTP, NATS or plugin implementations. Keep upstream architecture rules rather than introduce a framework.
3. **Auth threat model:** one generation owner; validate before publication, deny mixed credentials, preserve expiry, CSRF and identity continuity. Failures must not trigger unauthorized legacy fallback. Test negative cases and concurrent replacement.
4. **Data/rollback:** complete filenames are migration identity; historical files/checksums stay immutable. Numeric prefix overlap alone is not a duplicate. New names include gettok and preserve runner's numeric convention. Real old histories, no fake checksum acceptance; rollback cannot undo financial effects or re-enable stale accounts.
5. **Plugin limits:** SDK has UI, HTTP contributions, KV and scoped capabilities; it is not a replacement for primary authorization nor a full native payment provider lifecycle. Use host API and stable idempotency keys, no direct database coupling.
6. **Fork guard and maintainability:** baseline explicitly pinned, ancestry required; classify actual Git tree differences; exact reviewed path inventory, not loose globs; detect additions, changes, deletions and immutable migrations; updates require reviewed inventory changes. A checker must not automatically authorize its own changes or fetch arbitrary upstream head.
7. **E2E and delivery:** preserve the existing native E2E producer pin; no skipped tests counted as success, no approval fabrication, no stack upgrade. Prefer local verification when available and allow CI to run while continuing bounded work. Final merge only after all applicable checks and independent review.

## Out-of-scope follow-ups

Introduce additional independent plugins when a real product capability is approved. Implement shared Payments integration only with explicit contract and verified settlement/rollback design. Propose broadly reusable upstream extension hooks upstream instead of carrying permanent generic forks. Keep current code if isolation would make security or ownership worse.

## Related

[Upstream maintenance protocol](UPSTREAM.md), [upstream Plugin SDK](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/guides/plugins/sdk_reference.md), [plugin contracts](https://github.com/TokenFlux/TokenRouter/blob/9e84a29657efa8f75500dc45b6e71010db089b8d/docs/interfaces/plugin_contracts.md).

## Implementation review finding

The plugin contribution path needs two small host-owned seams: explicit central
credential detection for public routes, and assurance before signing an SDK
caller grant for an installation with `usage.self`. The latter uses a native
reader that includes owned-team usage. Preserve the existing SDK contracts and
legacy behavior; deny unqualified central access instead of widening the
personal-only policy. Cover both refusals and retain release/permission identity
across acquisition. A generic caller ticket issued before a permission upgrade
must not acquire `usage.self` authority afterwards: sign the admitted caller-only
usage scope at issuance and verify it at the native usage reader. Existing
unscoped tickets remain valid for other grant purposes, but need a fresh grant
for caller-only usage. This is integration safety, not a new plugin runtime.

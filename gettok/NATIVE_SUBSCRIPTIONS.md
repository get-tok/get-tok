# Native GetTok subscriptions

This change implements the native Desktop subscription plan in
[platform PR 78](https://github.com/agent-teams-ai/agent-teams-platform/pull/78).
The requirement baseline is
`51a25eb6bbd2cb921ed421c2609947a60271272f`.
Local qualification uses disposable accounts, fixed synthetic prices and controlled
payment and inference transports. It does not authorize production activation.

The [sandbox delivery plan](plans/native-subscriptions/README.md) covers the
Desktop journey, plan changes, NOWPayments and proposed Extra Credits. It
separates implementation work from the evidence needed to open sales.

## Source and ownership

| Repository | Inspected baseline | Role |
| --- | --- | --- |
| `get-tok/get-tok` | `3cf5b613627c5e5ee793dd2871d2bd559d656252` | Native identity, keys, subscriptions, financial settlement and portal |
| `777genius/agent-teams-ai` | `ece8522d7768e25fcc68de63dbb96ccba68c28f6` | Existing Desktop main, preload, renderer, runtime launch and Usage |
| `agent-teams-ai/payments-sdk` | [Pinned source candidate](../integrations/payments-host/vendor/source.json) (unpublished local archives) | Embedded payment implementation; Paddle and private NOWPayments sandbox provider |

The open Desktop runtime migration and Payments SDK adoption PRs are related
work, not assumed merged dependencies. The host vendors reproducible public SDK
packages pinned by [its artifact manifest](../integrations/payments-host/vendor/source.json).
Foundation remains a development dependency.

| Requirement | Existing owner | Bounded change | Verification boundary |
| --- | --- | --- | --- |
| Browser approval and scoped native connection | Identity and existing browser authentication | PKCE application grants, rotating credentials and retained revocation | Native Go identity API and installed TS consumer |
| Separate lead/member credentials | API Key ownership and native subscription permissions | Durable recipient operation with one hidden managed key | Identity/PostgreSQL plus actual Desktop runtime launch |
| Current connection, model and usage reads | Subscription, routing and Usage stores | Versioned read-only native resource contract | Real Go endpoint through the packed TS client |
| Checkout and management | Native orders and Payments SDK | Small private Node host and narrow Go facade | Actual SDK/public roles, PostgreSQL and Go HTTP consumer |
| One benefit for a paid cycle | Existing native subscription storage | Immutable purchase terms, evidence receipt, paid cycle and exact grant interval | Production migrations and payment PostgreSQL scenarios |
| Original-period completion | Existing billing command and settlement transaction | Retained native admission and measured completion command | Concurrent settlement, replay and late-completion PostgreSQL scenarios |
| No automatic customer overage | Existing native allocation owner | Explicit subscription-only policy with actual/customer/operator partition | Zero and positive wallet fixtures with independent expected values |
| Bounded accepted exposure | Existing gateway and transport | Payer lock, finite slots, qualified text bounds and one physical attempt | PostgreSQL races, HTTP transport and joined synthetic route |
| Existing subscription UX and Usage | Desktop controller, card, picker and ledger | Shared read model and persisted funding-source classification | Focused renderer/runtime tests and joined Electron journey |

## Why the additional durable records exist

| Record | Failure it owns | Existing mechanism retained |
| --- | --- | --- |
| Native authorization, grant and recipient | Interrupted approval, refresh, key creation and revocation | Identity decisions and API Key creation/deletion |
| Native purchase | Lost checkout result and immutable commercial correlation | Existing payment order and SDK operation identity |
| Payment receipt and conflict | Lost ACK, duplicate or contradictory evidence | SDK evidence delivery and native SQL transaction |
| Paid cycle | Repeated renewal and original-period attribution | One existing native subscription grant per verified period |
| Native admission | Concurrent allowance exhaustion, late work and unknown dispatch | Existing financial deduplication, settlement transaction and Usage repair |

These records carry authorization, correlation or unfinished work. They do not
introduce another wallet, provider mutation implementation or general commerce
ledger. The payment host is outside inference and token streaming.

## Selected synthetic exposure profile

The initial implementation admits OpenAI Chat Completions text with client-side
function tools. The recipient retains its selected group and exact model.
Audio, images, files, provider-billed tools, alternate protocols, multiple answers,
group fallback, dynamic tariffs and unpriced models are excluded from this
profile. Other native gateway profiles retain their existing behavior.

The purchased terms bound wire bytes, total output tokens, outstanding admissions
per payer and maximum cost per request. A native request has a 120-second deadline
and at most one physical upstream exchange. Redirects and repeated forwarding
cannot create another paid attempt. Current flat prices are checked before
admission and again before dispatch through the existing price resolver and
calculator, including the most expensive cache-write bucket.

Native dispatch deliberately retains the caller's request context through the
upstream Chat exchange. Unlike ordinary streaming, it must not detach from the
caller cancellation or the 120-second admission deadline: stopping the owning
Desktop runtime must stop the held upstream request. If durable dispatch was
already marked, cancellation is an uncertain outcome, not proof of zero usage;
the existing settlement and reconciliation owners retain custody. Requests
without a native dispatch fence keep the ordinary streaming detachment behavior
so final usage can still be read after a client disconnect.

The input envelope includes the runtime's complete tool schemas and retained team
context. A larger qualification envelope needs a matching conservative request-cost
bound in the fresh purchase's terms. Existing paid grants retain their original
limits, and allowance exhaustion still prevents automatic wallet spending.

Admission converts either supported client output limit into one
`max_completion_tokens` control, preserving an explicit smaller value and refusing
an excessive, null or conflicting limit. An omitted limit receives the purchased
maximum. The reviewed reasoning efforts are `none`, `low`, `medium` and `high`;
reasoning remains inside that total completion ceiling. Immediately before the
sole upstream exchange, the existing transport fence validates the actual final
JSON Chat request, input bytes, total output cap and exact admitted model. A
provider transformation that drops or increases the cap, changes the model or
switches protocol fails before durable dispatch and network work. This first
profile requires identity model mapping; provider aliases need their own route
qualification. The final validator preserves accepted wire bytes and does not
repair missing controls after provider transformation.

Route qualification must establish that input tokens, including protocol framing,
fit the declared wire-byte bound, that the provider honors the total output bound,
and that the measured provider cost fits the accepted exposure budget. The code
does not infer those guarantees for an arbitrary model or provider. Real Paddle
and DeepInfra qualification remains separate from the controlled synthetic route.
The qualified tariff must stay fixed until accepted work has drained: the existing
completion owner resolves prices after provider work. The dispatch guard does not
freeze a tariff. A price deployment requires pausing affected admissions, resolving
retained work and qualifying the replacement profile before reopening it.

The database fixture uses two outstanding admissions, a USD 2 per-request ceiling
and USD 0.50 remaining allowance. Twelve competing callers must retain exactly two
admissions. Two USD 1 completions must retain USD 2 actual cost, USD 0.50 purchased
coverage and USD 1.50 operator coverage; a wallet starting at either USD 0 or
USD 100 must remain unchanged. These are synthetic test parameters, not approved
commercial terms. The conservative admitted-cost envelope is `2 × USD 2 = USD 4`.
Admission also sums retained ceilings from older paid profiles. An expired
expensive request can therefore block a cheaper new profile until its original
custody settles, even when the new profile has unused request slots.

An admission occupies capacity until durable settlement or proof that dispatch
never began. Timeouts and disconnected clients do not renew that capacity. A
completion above its qualified ceiling retains its actual cost and holds new
admissions for that purchase. Missing analytics remain incomplete rather than
being reported as zero usage.

## Verification and review record

Implementation qualification is in progress. A written test or successful
migration does not establish a passing joined journey. The implementation PR
must record the actual command, result and tested revision for each boundary.

| Boundary | Required falsifier |
| --- | --- |
| 1. Scope and ownership | Two components can independently issue the same authority or financial effect |
| 2. Native authorization | A different account, stale credential or restored authority can obtain access |
| 3. Managed credentials and lead | Restart duplicates a key, or the lead borrows a teammate's credential |
| 4. Intent and exact terms | A retry, catalog edit or mismatched money changes an existing purchase |
| 5. Durable receipt and finalization | ACK precedes retained effect or held work |
| 6. Paid periods and recurrence | An early, repeated or failed renewal grants or resets allowance |
| 7. Concurrency and late work | Accepted excess debits a wallet or moves to a later paid period |
| 8. Restore and adverse evidence | Lost ACK duplicates benefit or an old reversal removes a newer grant |
| 9. Desktop and legacy behavior | Source switching, historical Usage or unrelated billing changes meaning |
| 10. Joined journey and artifacts | The actual candidate processes cannot reproduce the complete journey |

Self-review and independent implementation review are engineering evidence.
Neither constitutes a formal GitHub approval. Confirmed authorization, financial,
historical and required-UX defects must be fixed and rechecked before completion.

## Remaining external qualification

Current actual Paddle sandbox coverage and its remaining cases are recorded in
[the qualification snapshot](validation/paddle-sandbox-qualification.json).
Actual elapsed monthly renewal and live payments remain unqualified; controlled
synthetic evidence does not establish those provider outcomes.

The actual DeepInfra route is **NOT RUN / NOT QUALIFIED** until an authorized test
credential, exact model/group mapping and accepted numerical exposure budget are
available. No production credential or customer data is required for local work.

### NOWPayments sandbox provider

The private `@agent-teams/payments-nowpayments` package comes from the SDK source
candidate recorded in [the host artifact manifest](../integrations/payments-host/vendor/source.json).
Its local archives do not claim npm publication. The payment-host entrypoint
composes the NOWPayments sandbox provider when the host configuration has a
`manual` block, and GetTok re-reads recent waiting one-time purchases to recover
lost IPNs. The installed-service suite covers the synthetic path and, when its
live inputs are set, the real sandbox path including a lost-IPN recovery. Keep
manual checkout disabled outside a reviewed sandbox evaluation; production
qualification remains **NOT QUALIFIED**.
The first-receipt month anchor remains a synthetic fixture assumption; production
paid-time policy (provider-authoritative time versus first accepted receipt time)
has not been selected by the owner.

The source of deployment and recovery rules is
[Native GetTok subscription operations](../docs/operations/native_gettok_subscriptions.md).
That runbook includes the complete clean Linux prepare/run/cleanup commands and
ordered external qualification procedures with exact missing inputs. The current
native checkout gate admits the controlled synthetic profile, a distinct
merchant-specific sandbox evaluation profile, and one closed production profile,
`paddle_production_285500_v1` ([live merchant](../docs/operations/native_gettok_paddle_live.md)),
whose checkout opens only with `GETTOK_NATIVE_CHECKOUT_ENABLED=true`. The runbook owns the
[admitted profiles and evaluation terms](../docs/operations/native_gettok_subscriptions.md#paddle_sandbox_evaluation).
External evaluation requires a reviewed deployment and catalog; selecting its
profile does not establish provider qualification or permit production checkout.

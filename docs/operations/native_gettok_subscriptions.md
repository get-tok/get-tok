# Native GetTok subscription operations

The native Desktop connection and recurring subscription profile preserve the
existing owners of authentication, API keys, payment orders, allowance and Usage.
Enablement is explicit. New checkout can be stopped while payment evidence and
accepted-work recovery continue.

## State and authority

| State | Authority | Required behavior |
| --- | --- | --- |
| Browser authentication | Existing GetTok/Identity authentication | Native approval preserves the applicable sensitive-access policy |
| Application connection | Native Identity grant | Account, installation, client, resource and credential continuity remain bound |
| Recipient key | Existing API Key owner | Pending or revoked native bindings cannot spend, even before key cleanup finishes |
| Paid allowance | Native subscription grant | Only verified paid evidence creates an exact half-open period |
| Provider payment | Payments SDK inside the private host | Only public SDK roles mutate or reconcile the selected payment provider |
| Accepted inference | Existing native settlement transaction | Original payer, grant and policy survive expiry, revocation and renewal |
| Displayed history | Existing Usage owner | Incomplete analytics remain visible as unavailable or pending |

Application connection and paid subscription are independent. Expired or exhausted
allowance does not itself revoke permission to read account status or open the
existing portal. A revoked account or application grant still denies its scoped
operations. Browser redirects and local timers are not payment evidence.

## Enablement and shutdown

1. Apply the complete production migration set before opening traffic. Migrations
   324 and 325 add native authority and recurring-payment records alongside the
   existing owners; they do not create a second migrator.
2. Configure the canonical native origin and an authority epoch retained outside
   database backups. Remote origins require HTTPS; loopback HTTP is for isolated
   local qualification.
3. Configure independent private-host command and callback credentials through
   their environment references. Provider credentials remain with the SDK host.
4. Keep new checkout disabled until the selected merchant, catalog and request
   profile are qualified. This implementation admits new collection only under
   the explicit synthetic sandbox qualification profile.
5. Stop new checkout and affected admissions before draining. Preserve incoming
   payment evidence, accepted completions, measured-work recovery and recipient
   revocation until their retained work has completed or has an assigned operator.

The native inference profile uses a payer-wide outstanding-admission bound, finite
input/output limits and a single upstream attempt. A disconnected or timed-out
request keeps its capacity when dispatch may have occurred. Only a conditional
primary-database check proving no dispatch may release an unused admission.
The qualified model tariff stays fixed while accepted work remains unresolved,
because the existing completion calculator resolves its price after execution.
Before editing that tariff, pause affected admissions, drain or reconcile every
retained operation, and requalify the replacement request profile. Price checks
at admission and dispatch do not replace this deployment condition.

## Periods, coverage and incomplete work

| Observation | Financial result | Operational response |
| --- | --- | --- |
| Verified paid cycle | One immutable native grant with original start/end instants | Keep exact cycle and originating order identity |
| Pending or failed renewal | No new paid grant | Retain the prior paid interval and show the observed lifecycle state |
| Period-end cancellation | Future collection stops through the SDK | Existing paid interval and accepted work retain their facts |
| Duplicate delivery | Return the retained matching result | Do not issue another grant or reset counters |
| Conflicting identity/body | Retain the conflicting evidence and withhold ACK | Reconcile the original operation; do not create another purchase |
| Late completion | Settle against its original accepted paid period | Do not borrow a newer grant or wallet |
| Allowance exhausted by concurrent work | Preserve actual cost and explicit operator-covered excess | Stop new affected admission |
| Cost exceeds the qualified request ceiling | Preserve full cost and hold the purchase | Requalify the route before resuming |
| Financial commit fails after measurement | Retain the measured command and retry its original identity | Never repeat inference to reconstruct cost |
| Analytics missing after financial commit | Keep the financial outcome; mark observation incomplete | Repair through the existing Usage owner |
| Old-period refund or dispute | Hold the correlated original grant and preserve incurred usage | Do not remove an unrelated newer paid grant |

Native period counters use the exact purchased interval for 28-, 29-, 30- and
31-day months. Daily and weekly restrictions apply simultaneously; a positive
period remainder does not authorize a request when a shorter window is exhausted.
Generic extension, reset, revoke or chain shifting cannot rewrite paid terms.

Measured-completion recovery is bounded to 25 records per pass and ten automatic
attempts per record. Unrepaired work remains retained for inspection. A stopped
worker or exhausted retry count does not erase the obligation or prove zero cost.
The full native authority must remain enabled until this work has drained.

## Backup, restore and rollback

1. Stop new authority, checkout and affected inference before restoring either
   owner. Preserve original payment and completion evidence.
2. Rotate the externally retained native authority epoch before a restored
   GetTok database accepts traffic. Old database rows and stale key caches must
   not revive revoked spend authority. Clients reconnect under the new epoch.
3. Compare original SDK deliveries with native receipt exports using public
   recovery contracts. When GetTok is behind an SDK ACK, arrange republication
   of the original evidence; do not start another purchase.
4. When the SDK is behind native effects, retain the native receipt and grant
   identities and reconcile the original operation. Restoring a producer namespace
   or changing a configuration alias must not create another financial cycle.
5. Reconcile retained admissions and measured completions before reopening the
   affected payer. An expired lease or restored counter is not proof that prior
   provider work did not occur.
6. Use a rollback binary that understands native grants and their authority
   fences. An older binary that treats them as ordinary grants can reintroduce
   wallet fallback or mutable period semantics and is not a safe rollback.

Database backups include the native purchase, receipt, conflict, cycle, admission,
grant, recipient and ordinary financial records together. This does not replace
the SDK's independently owned database backup and public recovery process.
Do not clear a hold, edit a balance or delete a receipt to make recovery look complete.

## Local qualification entrypoints

The repository launcher `backend/tools/native-postgres.sh` owns a fresh loopback
PostgreSQL cluster and runs its command in the same process/network namespace.
It keeps durability enabled and removes only the newly created cluster. The
existing PostgreSQL test helper creates a separate migrated database per test.

Use the package scripts in
[native-client](../../integrations/native-client/package.json) and
[payments-host](../../integrations/payments-host/package.json) for generation,
installed-consumer checks and builds. Exact source baselines, requirement owners,
synthetic parameters and outstanding qualification are recorded in
[the implementation manifest](../../gettok/NATIVE_SUBSCRIPTIONS.md).

Local fixtures do not qualify a real merchant, actual provider notification
configuration or live model route. Record external results separately and leave
them **NOT RUN / NOT QUALIFIED** when authorized sandbox inputs are unavailable.

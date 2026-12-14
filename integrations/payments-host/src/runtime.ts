import { assertIdentifier, createPaymentReconciler, createPayments, paidOffer, sameScope } from '@agent-teams/payments-core';
import type { ErrorCode, EvidenceMessage, OfferSnapshot, PaidPlanSource, PaymentScope, Payments, PlanChangeBilling, ReconciliationQuery, ScanCheckpoint, VerifiedInput } from '@agent-teams/payments-core';
import type { PaymentProvider, ProviderResult } from '@agent-teams/payments-core/provider';
import type { PaymentOperation } from '@agent-teams/payments-core/store';
import { createPaddleProvider, createPaddleReconciliationSource } from '@agent-teams/payments-paddle';
import type { PaddleProviderOptions } from '@agent-teams/payments-paddle';
import { createPostgresPaymentJobs, createPostgresPaymentRecovery, createPostgresPaymentStore, migratePaymentSchema } from '@agent-teams/payments-postgres';
import type { PaymentJobStopResult, PaymentPostgresDatabase, PostgresPaymentJobs } from '@agent-teams/payments-postgres';
import { createPgBossPaymentTransport } from '@agent-teams/payments-postgres/pg-boss';
import { deliverEvidence, privateEndpoint, validSecret } from './transport.js';
import { startHttpHost } from './http.js';
import type { HttpOptions } from './http.js';

// runtime.ts composes the existing Payments SDK with one durable PostgreSQL
// namespace and its existing pg-boss worker transport. GetTok calls the private
// command listener, Paddle events enter SDK custody, and SDK publications reach
// the native consumer through one authenticated callback. Native allowances and
// inference settlement remain outside this process and its database schema.
//
// Schema migration is a separate explicit operation performed with a migration
// role. Ordinary startup checks the installed namespace and registers the stable
// consumer identity before accepting commands. Shutdown closes ingress, stops
// SDK admission and workers, then joins both drains while the caller retains its
// borrowed database pool. Recovery is a separate administration capability with
// the SDK's existing external-fence and checkpoint requirements.
//
// A plan change takes its billing from this file, not from the caller:
// resolvePlanChangeBilling compares catalog plan ranks with the plan the binding
// is paid for now and repeats a retried request's first billing, so the SDK sees
// the same command it already answered.

/** HostNamespace identifies the durable database owner and its existing worker transport namespace. */
export type HostNamespace = Readonly<{
  database: PaymentPostgresDatabase; // Borrowed qualified database capability.
  paymentSchema: string; // Stable SDK correctness schema.
  jobSchema: string; // SDK queue transport schema.
  scope: PaymentScope; // Canonical financial connection identity.
  producerNamespace: string; // Stable evidence producer identity.
  consumerId: string; // Stable native receiver identity.
  onError: (error: Error) => void; // Host-owned diagnostic error sink.
}>;

/** Shared scoped options retain the existing custody and delivery boundaries. */
type ScopedOptions = HostNamespace & Readonly<{
  offers: readonly OfferSnapshot[]; // Immutable server-owned catalog revisions.
  serviceSecret: string; // Private GetTok command credential.
  callbackSecret: string; // Independent native receipt credential.
  callbackUrl: string; // Authenticated native consumer endpoint.
  maxConcurrentMutations?: number; // Per-process external mutation ceiling.
}>;

/** ManualScopeOptions accepts only a composed synthetic provider and its separate trusted scope. */
export type ManualScopeOptions = ScopedOptions & Readonly<{
  provider: PaymentProvider & Readonly<{
    verifyWebhook: (body: Uint8Array, signature: string) => ProviderResult<VerifiedInput> | Promise<ProviderResult<VerifiedInput>>;
  }>;
}>;

/** RuntimeOptions preserves the original Paddle deployment and admits at most one explicit synthetic manual scope. */
export type RuntimeOptions = ScopedOptions & Readonly<{
  paddle: Omit<PaddleProviderOptions, 'scope'>;
  planChanges?: boolean; // Opens the recurring change-plan route; omitted means unsupported.
  manual?: ManualScopeOptions;
  port?: number;
  hostname?: string;
}>;

/** validOffer is the single host admission rule for catalog offers of either collection profile.
 * Recurring offers carry exactly one provider price line; one-time offers carry no line and an exact
 * positive fixed USD quote. Both deployment parsing and runtime composition use this same check.
 * An optional planRank must be a non-negative safe integer, the SDK's own rule, so a bad rank stops
 * startup instead of making the SDK treat the offer as invalid at checkout or plan change time.
 */
export function validOffer(value: unknown, applicationId: string, profile: 'monthly' | 'one_time'): value is OfferSnapshot {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return false;
  const offer = value as OfferSnapshot;
  try {
    for (const field of ['applicationId', 'offerId', 'version', 'policyVersion'] as const) assertIdentifier(offer[field]);
    if (offer.applicationId !== applicationId || offer.profile !== profile || offer.currency !== 'USD' ||
        offer.allowZeroTotal !== false || !Array.isArray(offer.lines) ||
        (offer.planRank !== undefined && !(Number.isSafeInteger(offer.planRank) && offer.planRank >= 0))) {
      return false;
    }
    if (profile === 'monthly') {
      const line = offer.lines[0];
      if (offer.fixedQuote !== undefined || offer.lines.length !== 1 || line?.quantity !== 1) return false;
      assertIdentifier(line.providerPriceRef);
      assertIdentifier(line.benefitSlotId);
      return true;
    }
    const quote = offer.fixedQuote;
    if (offer.lines.length !== 0 || quote === undefined || quote.amount.currency !== offer.currency) return false;
    assertIdentifier(quote.quoteId);
    assertIdentifier(quote.benefitSlotId);
    return /^[1-9][0-9]{0,17}$/u.test(quote.amount.minorUnits);
  } catch {
    return false;
  }
}

/** PlanChangeSources reads the retained request and the buyer's binding for one plan change. */
export type PlanChangeSources = Readonly<{
  findRequest: (buyerId: string, requestKey: string) => Promise<PaymentOperation | undefined>; // Buyer-scoped SDK request lookup.
  // readBinding returns the binding only when it belongs to the named buyer. Undefined, for a
  // missing binding or one of another buyer, makes the plan change ownership_mismatch.
  readBinding: (buyerId: string, bindingId: string) => Promise<PaidPlanSource | undefined>;
}>;

/** planChangeSources reads plan change inputs through the same SDK store and buyer read the SDK's
 * own changePlan admission uses, so the host and the SDK judge one request from the same records.
 * The store lookup is fixed to the scope; the binding read returns nothing for another buyer.
 */
export function planChangeSources(
  store: Readonly<{ findRequest: (scope: PaymentScope, buyerId: string, requestKey: string) => Promise<PaymentOperation | undefined> }>,
  payments: Pick<Payments, 'readObservedSubscription'>,
  scope: PaymentScope,
): PlanChangeSources {
  return {
    findRequest: (buyerId, requestKey) => store.findRequest(scope, buyerId, requestKey),
    readBinding: async (buyerId, bindingId) => (await payments.readObservedSubscription(buyerId, bindingId))?.binding,
  };
}

/** PlanChangeCommand names one buyer's requested plan change before the host picks its billing. */
export type PlanChangeCommand = Readonly<{ buyerId: string; bindingId: string; requestKey: string; offerId: string }>;

/** resolvePlanChangeBilling chooses the billing of one recurring plan change, or the refusal to
 * return without calling the SDK.
 *
 * A known request key repeats the billing stored with its operation. After an upgrade the paid
 * plan is the target, so recomputing would turn a retry into next_renewal, and the SDK, which
 * compares billing on replay, would answer conflict instead of the original result. A key used
 * by another command gets that same conflict. A new key reads the buyer's own binding, and a
 * binding of another buyer is ownership_mismatch before any rank is looked at.
 *
 * The paid plan is the SDK's paidOffer at the given time: it starts from the plan before the first
 * recorded change and follows every confirmed immediate change and every confirmed renewal-time
 * change whose period has ended. A higher target rank is an upgrade billed
 * now; the same or a lower rank waits for the renewal, which also cancels a pending downgrade when
 * the target is the paid plan. Ranks come from the current catalog by offer ID, as the SDK reads
 * them, and only a plan the catalog no longer has falls back to the rank in its own snapshot.
 * A plan without a rank on either side is catalog_mismatch, the SDK's answer for the same case.
 */
export async function resolvePlanChangeBilling(sources: PlanChangeSources, catalog: ReadonlyMap<string, OfferSnapshot>, command: PlanChangeCommand, at: string): Promise<PlanChangeBilling | ErrorCode> {
  const retained = await sources.findRequest(command.buyerId, command.requestKey);
  if (retained !== undefined) return retained.kind === 'plan_change' && retained.planChange !== undefined ? retained.planChange.billing : 'conflict';
  const binding = await sources.readBinding(command.buyerId, command.bindingId);
  if (binding === undefined) return 'ownership_mismatch';
  const paid = paidOffer(binding, at);
  const paidRank = catalog.has(paid.offerId) ? catalog.get(paid.offerId)?.planRank : paid.planRank;
  const targetRank = catalog.get(command.offerId)?.planRank;
  if (paidRank === undefined || targetRank === undefined) return 'catalog_mismatch';
  return targetRank > paidRank ? 'prorated_now' : 'next_renewal';
}

/** RuntimeCloseError retains every failed cleanup and the SDK's unresolved-work report for operators. */
export class RuntimeCloseError extends AggregateError {
  readonly report: PaymentJobStopResult; // Last observed SDK drain state.

  /** RuntimeCloseError retains independent cleanup failures without discarding the durable work diagnostic. */
  constructor(errors: readonly unknown[], report: PaymentJobStopResult) {
    super(errors, 'Payment host shutdown incomplete');
    this.name = 'RuntimeCloseError';
    this.report = report;
  }
}

/** RuntimeStartupError identifies failed startup whose cleanup still retains borrowed physical resources. */
export class RuntimeStartupError extends AggregateError {
  /** RuntimeStartupError preserves both failures so deployment code cannot close a pool before accepted work drains. */
  constructor(startup: unknown, cleanup: unknown) {
    super([startup, cleanup], 'Payment host startup and cleanup failed');
    this.name = 'RuntimeStartupError';
  }
}

/** migrateHost installs SDK-owned correctness and worker schemas using an explicitly provided migration role.
 * Invoke it before deploying a new runtime. Startup deliberately does not acquire schema-creation authority,
 * and this operation never modifies GetTok's separately owned native payment or grant tables.
 */
export async function migrateHost(options: HostNamespace): Promise<void> {
  await migratePaymentSchema({ database: options.database, schema: options.paymentSchema, scope: options.scope });
  await createPgBossPaymentTransport(options).bootstrap();
}

/** openRecovery exposes the SDK's supported administration surface outside the buyer HTTP process.
 * Callers must establish and retain the documented external deployment fence before restoring either owner.
 * Public checkpoints, original-message exports and restored-consumer backfill preserve the original namespace.
 */
export function openRecovery(options: HostNamespace) {
  return createPostgresPaymentRecovery({
    database: options.database,
    schema: options.paymentSchema,
    scope: options.scope,
    producerNamespace: options.producerNamespace,
  });
}

/** closeWork stops new SDK work and observes every independent drain before allowing pool cleanup.
 * A stop failure must not suppress the other owner's drain, because that could leave physical provider
 * calls or native receipt requests using a closed pool. Both drain results are retained, and a failed
 * cleanup is reported with the SDK's remaining work counts. Durable pending work remains in its original
 * namespace and is resumed by the next qualified process rather than discarded during shutdown.
 */
async function closeWork(payments: Payments, jobs: PostgresPaymentJobs): Promise<PaymentJobStopResult> {
  const failures: unknown[] = [];
  try {
    payments.stop();
  } catch (error) {
    failures.push(error);
  }
  try {
    await jobs.stop();
  } catch (error) {
    failures.push(error);
  }
  // Both independent owners must drain even if one stop or drain fails, since they still borrow the same database capability.
  const drains = await Promise.allSettled([jobs.drain(), payments.drain()]);
  for (const result of drains) {
    if (result.status === 'rejected') failures.push(result.reason);
  }
  const report = jobs.status();
  if (failures.length !== 0) throw new RuntimeCloseError(failures, report);
  return report;
}

/** nativePurchaseKey recovers the native request key from the SDK's public immutable purchase read.
 * Initial checkout responses may be lost before GetTok learns its generated SDK intent identity. The
 * original buyer-scoped purchase retains that request key, allowing the callback to carry an authenticated
 * detached correlation header without modifying the SDK's evidence digest or adding another mapping store.
 * Unbound held evidence remains custodied without inventing an order, while a resolvable purchase must
 * match both identities before its retained key can accompany a native fulfillment request.
 */
async function nativePurchaseKey(message: EvidenceMessage, payments: Payments): Promise<string | undefined> {
  const identity = message.kind === 'complete' && message.completion !== undefined
    ? { buyerId: message.completion.buyerId, intentId: message.completion.intentId }
    : message.kind === 'subscription_complete'
      ? { buyerId: message.binding.buyerId, intentId: message.binding.originatingIntentId }
      : undefined;
  if (identity === undefined) return undefined;
  const purchase = await payments.readPurchase(identity.buyerId, identity.intentId);
  if (purchase === undefined || purchase.intent.buyerId !== identity.buyerId || purchase.intent.intentId !== identity.intentId) {
    throw new Error('Payment evidence purchase correlation unavailable');
  }
  return purchase.intent.requestKey;
}

/** startRuntime composes the supported SDK packages and opens ingress after durable worker registration.
 * The caller owns the database pool and must retain it until close resolves. Catalog snapshots are
 * copied before serving, so mutable configuration cannot rewrite an already selected offer revision.
 * Startup failure drains constructed SDK work; shutdown shares one physical attempt among callers.
 * Recovery administration and provider reconciliation stay separate capabilities from buyer commands,
 * while the existing SDK worker executes admitted scans, inbox work, publications and receipt delivery.
 */
async function startScope(options: RuntimeOptions | ManualScopeOptions) {
  if (!validSecret(options.serviceSecret) || !validSecret(options.callbackSecret) || options.serviceSecret === options.callbackSecret) {
    throw new TypeError('Payment command and callback credentials must be valid and distinct');
  }
  privateEndpoint(options.callbackUrl);
  const manual = 'provider' in options;
  const planChanges = !('provider' in options) && options.planChanges === true;
  const offers = new Map<string, OfferSnapshot>();
  for (const offer of options.offers) {
    if (!validOffer(offer, options.scope.applicationId, manual ? 'one_time' : 'monthly') || offers.has(offer.offerId)) {
      throw new TypeError('Invalid or repeated native payment offer');
    }
    offers.set(offer.offerId, structuredClone(offer));
  }
  const paddle = 'paddle' in options ? createPaddleProvider({ ...options.paddle, scope: options.scope }) : undefined;
  const provider = 'provider' in options ? options.provider : paddle!;
  if (!sameScope(provider.scope, options.scope)) throw new TypeError('Payment provider scope mismatch');
  const transport = createPgBossPaymentTransport(options);
  const jobs = createPostgresPaymentJobs({ ...options, transport, concurrency: 2 });
  const store = await createPostgresPaymentStore({
    database: options.database,
    schema: options.paymentSchema,
    scope: options.scope,
    queue: jobs.queue,
  });
  const payments = createPayments({
    scope: options.scope,
    producerNamespace: options.producerNamespace,
    provider,
    store,
    maxConcurrentMutations: options.maxConcurrentMutations ?? 2,
    catalog: {
      async resolveOffer(scope, offerId) {
        if (!sameScope(scope, options.scope)) return undefined;
        return offers.get(offerId);
      },
    },
  });
  const reconciler = paddle === undefined ? undefined : createPaymentReconciler({ scope: options.scope, store, source: createPaddleReconciliationSource(paddle) });
  let http: HttpOptions;
  try {
    await payments.registerConsumer(options.consumerId);
    await jobs.start({
      payments,
      store,
      consumers: {
        [options.consumerId]: async (message) => {
          const purchaseKey = await nativePurchaseKey(message, payments);
          return deliverEvidence(message, {
            url: options.callbackUrl,
            secret: options.callbackSecret,
            scope: options.scope,
            producerNamespace: options.producerNamespace,
            ...(purchaseKey === undefined ? {} : { purchaseKey }),
          });
        },
      },
      ...(reconciler === undefined ? {} : { async resumeScan(checkpoint: Parameters<typeof reconciler.resumeScan>[0]) {
        await reconciler.resumeScan(checkpoint);
      } }),
      // Unknown mutations remain held until an operator reviews correlated evidence; transport retries never permit new provider dispatch.
      async inspectUnknown() {
        return 'review';
      },
    });
    http = {
      payments,
      scope: options.scope,
      serviceSecret: options.serviceSecret,
      async resolvePurchaseOffer(buyerId, offerId, requestKey) {
        const retained = await store.findRequest(options.scope, buyerId, requestKey);
        if (retained === undefined) return offers.get(offerId);
        if (retained.kind !== 'purchase' || retained.intentId === undefined) return undefined;
        const purchase = await payments.readPurchase(buyerId, retained.intentId);
        if (purchase === undefined || purchase.intent.requestKey !== requestKey) {
          throw new Error('Original payment request terms are unavailable');
        }
        // An original request may outlive the current catalog deployment. Compare its
        // immutable saved terms before the SDK returns that same operation without dispatch.
        return purchase.intent.offer.offerId === offerId ? purchase.intent.offer : undefined;
      },
      // Only the recurring scope changes plans, and only once the deployment opts in. A one-time
      // NOWPayments profile has no subscription, and a deployment without planChanges keeps every
      // change away from Paddle; without this resolver the route answers unsupported before the SDK.
      ...(!planChanges ? {} : {
        resolvePlanChangeBilling: (buyerId: string, bindingId: string, requestKey: string, offerId: string) => resolvePlanChangeBilling(
          planChangeSources(store, payments, options.scope), offers, { buyerId, bindingId, requestKey, offerId }, new Date().toISOString()),
      }),
      verifyWebhook: provider.verifyWebhook.bind(provider),
      ...(reconciler === undefined ? {} : {
        /** scheduleWebhookReconciliation persists a read-only SDK scan after raw custody.
         * The verified event supplies identity and time, while the configured reconciler
         * supplies financial scope. Unsupported observations, including simulator
         * diagnostics, cannot schedule financial recovery. Admission uses no provider
         * network call and finishes before the HTTP acknowledgement. Existing
         * workers acquire authenticated facts
         * and retain failures or gaps. Repeated notifications reuse the exact checkpoint;
         * periodic overlapping scans remain necessary when the event is not yet visible
         * through Paddle's event listing.
         */
        async scheduleWebhookReconciliation(input: VerifiedInput) {
          const source = input.source;
          if (source.kind !== 'verified_webhook' || source.eventType !== 'transaction.completed' ||
              input.observation.kind === 'unsupported') return;
          if (source.eventId === undefined || source.occurredAt === undefined) {
            throw new Error('Completed webhook reconciliation identity unavailable');
          }
          const occurred = Date.parse(source.occurredAt);
          if (!Number.isFinite(occurred)) throw new Error('Invalid completed webhook time');
          // API1 raw completion can omit nullable proration fields. Preserve that
          // uncertainty and ask the existing SDK worker for authenticated API evidence.
          // Exclusive bounds overlap the event even with submillisecond timestamps;
          // stable identity makes replay admit the same checkpoint rather than work
          // under a new cursor. Periodic scans still cover delayed API visibility.
          const result = await reconciler.beginScan({
            scanId: `webhook-reconcile-${source.eventId}`,
            epoch: 'webhook-reconciliation-v1',
            query: {
              kind: 'events',
              from: new Date(occurred - 1000).toISOString(),
              to: new Date(occurred + 1000).toISOString(),
              eventType: 'transaction.completed',
              perPage: 100,
              purpose: 'catch_up',
              queryVersion: 'paddle-events/1',
            },
          });
          if (result.kind !== 'saved') throw new Error('Webhook reconciliation admission unavailable');
        },
      }),
      ...(manual ? { webhookPath: '/webhooks/nowpayments', signatureHeader: 'x-nowpayments-sig' } : {}),
    };
  } catch (error) {
    // Preserve the initiating failure together with any cleanup failure instead of reporting a partially started host as usable.
    try {
      await closeWork(payments, jobs);
    } catch (cleanup) {
      throw new RuntimeStartupError(error, cleanup);
    }
    throw error;
  }
  return {
    http,
    reconcile(scanId: string, epoch: string, query: ReconciliationQuery) {
      if (reconciler === undefined) throw new Error('Provider scan is not qualified');
      return reconciler.beginScan({ scanId, epoch, query });
    },
    // Periodic catch-up admits, reads and redrives its own scans through the same SDK owner.
    scans: reconciler === undefined ? undefined : {
      begin: (scanId: string, epoch: string, query: ReconciliationQuery) => reconciler.beginScan({ scanId, epoch, query }),
      read: (scanId: string) => store.readCheckpoint(options.scope, scanId),
      retry: (checkpoint: ScanCheckpoint) => reconciler.retryScan(checkpoint),
    },
    close: () => closeWork(payments, jobs),
    status: () => jobs.status(),
  };
}

/** validateManualNamespace rejects mixed or overlapping scopes before any schema, SDK worker or listener exists.
 * Both providers share one sandbox application and database, while merchant, schemas and producer identity
 * remain separate. Migration runs it as well, so a bad configuration cannot create schemas first.
 */
export function validateManualNamespace(primary: HostNamespace, manual: HostNamespace): void {
  const schemas = [primary.paymentSchema, primary.jobSchema, manual.paymentSchema, manual.jobSchema];
  if (primary.scope.environment !== 'sandbox' || primary.scope.provider !== 'paddle' ||
      primary.scope.applicationId !== manual.scope.applicationId ||
      manual.scope.environment !== 'sandbox' || manual.scope.provider !== 'nowpayments' ||
      primary.scope.paymentAccountId === manual.scope.paymentAccountId ||
      primary.database !== manual.database || new Set(schemas).size !== schemas.length ||
      primary.producerNamespace === manual.producerNamespace) {
    throw new TypeError('Invalid synthetic manual payment namespace');
  }
}

/** validateManual adds the serving checks: all four private credentials differ and the provider owns the manual scope. */
function validateManual(options: RuntimeOptions, manual: ManualScopeOptions): void {
  validateManualNamespace(options, manual);
  const credentials = [options.serviceSecret, options.callbackSecret, manual.serviceSecret, manual.callbackSecret];
  if (new Set(credentials).size !== credentials.length || !sameScope(manual.scope, manual.provider.scope)) {
    throw new TypeError('Invalid synthetic manual payment namespace');
  }
}

/** startRuntime shares one HTTP listener and the caller's pool across independently scoped SDK custody. */
export async function startRuntime(options: RuntimeOptions) {
  if (options.manual !== undefined) validateManual(options, options.manual);
  const scopes: Awaited<ReturnType<typeof startScope>>[] = [];
  let listener: Awaited<ReturnType<typeof startHttpHost>>;
  try {
    scopes.push(await startScope(options));
    if (options.manual !== undefined) scopes.push(await startScope(options.manual));
    const first = scopes[0]!;
    listener = await startHttpHost({
      ...first.http,
      ...(options.port === undefined ? {} : { port: options.port }),
      ...(options.hostname === undefined ? {} : { hostname: options.hostname }),
    }, scopes.slice(1).map((scope) => scope.http));
  } catch (error) {
    const closed = await Promise.allSettled(scopes.map((scope) => scope.close()));
    const failures = closed.filter((result) => result.status === 'rejected').map((result) => result.reason);
    if (failures.length !== 0) throw new RuntimeStartupError(error, new AggregateError(failures));
    throw error;
  }
  let closing: Promise<PaymentJobStopResult> | undefined;
  return {
    port: listener.port,
    // The existing recurring scan API remains scoped to the original provider. Manual collection uses authenticated reads.
    reconcile: scopes[0]!.reconcile,
    scans: scopes[0]!.scans,
    close(): Promise<PaymentJobStopResult> {
      closing ??= (async () => {
        const failures: unknown[] = [];
        try {
          await listener.close();
        } catch (error) {
          failures.push(error);
        }
        const closed = await Promise.allSettled(scopes.map((scope) => scope.close()));
        for (const result of closed) if (result.status === 'rejected') failures.push(result.reason);
        const reports = scopes.map((scope) => scope.status());
        const report = {
          transportStopped: reports.every((value) => value.transportStopped),
          admittedHandlers: reports.reduce((sum, value) => sum + value.admittedHandlers, 0),
          unresolvedExternalCalls: reports.reduce((sum, value) => sum + value.unresolvedExternalCalls, 0),
          pendingCoreWork: reports.reduce((sum, value) => sum + value.pendingCoreWork, 0),
        };
        if (failures.length !== 0) throw new RuntimeCloseError(failures, report);
        return report;
      })().catch((error: unknown) => {
        closing = undefined;
        throw error;
      });
      return closing;
    },
  };
}

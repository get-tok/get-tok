import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { Pool } from 'pg';
import { assertIdentifier, assertScope } from '@agent-teams/payments-core';
import type { OfferSnapshot, PaymentScope } from '@agent-teams/payments-core';
// Type only, erased from the build, so a Paddle-only host still never loads the NOWPayments adapter.
import type { NowPaymentsSandboxOptions } from '@agent-teams/payments-nowpayments';
import { createNodePostgresPaymentDatabase } from '@agent-teams/payments-postgres/node-postgres';
import { startCatchUpScans, validateCatchUpConfig } from './catch-up.js';
import type { CatchUpScanConfig } from './catch-up.js';
import { migrateHost, startRuntime, RuntimeStartupError, validateManualNamespace, validOffer } from './runtime.js';
import type { HostNamespace, ManualScopeOptions } from './runtime.js';
import { privateEndpoint, validSecret } from './transport.js';

// main.ts starts the opt-in GetTok payment host from an operator-owned
// configuration and separate secret environment references. The ordinary
// GetTok service does not require this process for inference or status reads.
// Migrations use an explicit command and a separately supplied database role,
// while normal serving borrows the installed correctness and worker schemas.
//
// The process opens HTTP only after its SDK workers are ready. Shutdown signals
// join the host's physical drain before ending the database pool, preserving
// accepted provider and native-consumer work during normal termination. Missing
// enablement or credentials fails before any payment dispatch, and so does a
// production NOWPayments block while the SDK has no qualified production
// provider. Configuration and provider failures are reported without printing
// secret values or raw financial payloads to process output.

/** HostConfig contains stable deployment identities and the immutable server-owned recurring catalog. */
export type HostConfig = Readonly<{
  scope: PaymentScope; // Canonical merchant application namespace.
  producerNamespace: string; // Stable SDK evidence producer.
  consumerId: string; // Stable native receipt consumer.
  paymentSchema: string; // SDK correctness table schema.
  jobSchema: string; // Existing SDK worker schema.
  callbackUrl: string; // Private native evidence endpoint.
  webhookEndpointId: string; // Provider notification endpoint identity.
  offers: readonly OfferSnapshot[]; // Immutable catalog offer revisions.
  hostname?: string; // Listener bind address override.
  port?: number; // Listener port; zero is dynamic.
  maxConcurrentMutations?: number; // Per-process external mutation ceiling.
  catchUpScan?: CatchUpScanConfig; // Optional periodic event-type scan chains.
  // planChanges opens /v1/subscriptions/change-plan for the recurring scope when true. Omitted or
  // false keeps the route answering unsupported, so no plan change reaches Paddle before GetTok grants it.
  planChanges?: boolean;
  manual?: ManualHostConfig; // Optional NOWPayments sandbox one-time scope.
}>;

/** ManualHostConfig is the separately owned NOWPayments sandbox scope: its own merchant, schemas, producer and consumer. */
export type ManualHostConfig = Readonly<{
  scope: PaymentScope; // NOWPayments sandbox financial namespace.
  producerNamespace: string; // Stable manual evidence producer.
  consumerId: string; // Stable manual native receipt consumer.
  paymentSchema: string; // Manual SDK correctness schema.
  jobSchema: string; // Manual SDK worker schema.
  callbackUrl: string; // Private native evidence endpoint for the manual scope.
  webhookEndpointId: string; // IPN endpoint identity.
  ipnCallbackUrl: string; // Public HTTPS URL ending at /webhooks/nowpayments.
  // feePaidByUser and underpaymentToleranceBps are always resolved after reading: an omitted field takes
  // defaultFeePaidByUser or defaultUnderpaymentToleranceBps, an explicit one keeps the operator's value.
  feePaidByUser: boolean; // true adds the NOWPayments fees to the buyer's payment, false takes them from the payout.
  underpaymentToleranceBps: number; // Accepted crypto shortfall in basis points of the quoted amount; the SDK caps it at 500.
  simulatedSandboxCollection?: boolean; // Sandbox only: accept the sandbox's simulated zero collection.
  offers: readonly OfferSnapshot[]; // Immutable one-time fixed-quote offers.
}>;

const schemaPattern = /^[a-z][a-z0-9_]{0,47}$/u;

/** defaultFeePaidByUser and defaultUnderpaymentToleranceBps are GetTok's NOWPayments collection policy
 * for a manual block that leaves them out. The buyer pays the NOWPayments fees on top of the fixed USD
 * quote, so the merchant keeps the tariff, and a shortfall of up to 1% of the quoted crypto amount
 * (rounding or a wallet fee) still pays the quote and is flagged for review. The SDK's own default stays
 * exact because a library cannot choose a merchant's risk. Sources and the operator consequences are in
 * docs/operations/native_gettok_subscriptions.md, section "Collection policy".
 */
const defaultFeePaidByUser = true;
const defaultUnderpaymentToleranceBps = 100;

/** ProviderUnavailableError refuses a configured scope that no qualified SDK provider can serve yet.
 * Its fixed message names no secret, merchant or payment, so the entrypoint prints it for the operator
 * instead of the generic failure line.
 */
export class ProviderUnavailableError extends Error {
  /** constructor keeps the error name visible in logs and stack traces. */
  constructor(message: string) {
    super(message);
    this.name = 'ProviderUnavailableError';
  }
}

/** readManualConfig validates the optional NOWPayments block before any provider or listener exists.
 * A production block is read and checked like a sandbox one, then refused with ProviderUnavailableError:
 * the pinned SDK exports `createNowPaymentsProductionProvider`, but it stays unqualified until one small
 * real payment confirms the `actually_paid` rule, so this host does not compose it, and the sandbox
 * provider must never serve a production scope. Both `serve` and `migrate` read the configuration
 * first, so neither starts.
 */
function readManualConfig(value: unknown, applicationId: string): ManualHostConfig {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) throw new TypeError('Invalid manual payment configuration');
  const raw = value as Record<string, unknown>;
  assertScope(raw['scope']);
  const scope = raw['scope'] as PaymentScope;
  if (scope.provider !== 'nowpayments' || (scope.environment !== 'sandbox' && scope.environment !== 'production') || scope.applicationId !== applicationId) {
    throw new TypeError('Manual payments require a NOWPayments sandbox or production scope of the same application');
  }
  if (scope.environment === 'production' && raw['simulatedSandboxCollection'] !== undefined) {
    throw new TypeError('Simulated sandbox collection is not allowed in a production scope');
  }
  for (const field of ['producerNamespace', 'consumerId', 'paymentSchema', 'jobSchema', 'webhookEndpointId']) assertIdentifier(raw[field]);
  if (!schemaPattern.test(raw['paymentSchema'] as string) || !schemaPattern.test(raw['jobSchema'] as string) || raw['paymentSchema'] === raw['jobSchema']) {
    throw new TypeError('Invalid manual payment schema');
  }
  if (typeof raw['callbackUrl'] !== 'string' || typeof raw['ipnCallbackUrl'] !== 'string') throw new TypeError('Missing manual payment endpoints');
  privateEndpoint(raw['callbackUrl']);
  // Only an omitted field takes GetTok's policy; an explicit null or mistyped value is refused, so a
  // broken document never silently changes what the buyer is asked to send. The SDK factory still
  // enforces the tolerance ceiling when the provider is built.
  const feePaidByUser = raw['feePaidByUser'] === undefined ? defaultFeePaidByUser : raw['feePaidByUser'];
  const tolerance = raw['underpaymentToleranceBps'] === undefined ? defaultUnderpaymentToleranceBps : raw['underpaymentToleranceBps'];
  if (typeof feePaidByUser !== 'boolean' ||
      (raw['simulatedSandboxCollection'] !== undefined && typeof raw['simulatedSandboxCollection'] !== 'boolean') ||
      !Number.isSafeInteger(tolerance) || (tolerance as number) < 0) {
    throw new TypeError('Invalid manual payment fee or collection policy');
  }
  const offers = raw['offers'];
  if (!Array.isArray(offers) || offers.length === 0 || offers.length > 16 || !offers.every((offer) => validOffer(offer, applicationId, 'one_time'))) {
    throw new TypeError('Unsupported manual payment offer profile');
  }
  if (scope.environment === 'production') {
    throw new ProviderUnavailableError('Production NOWPayments is not available: the Payments SDK has no qualified production NOWPayments provider yet. Remove the production manual block until that SDK release.');
  }
  return { ...(structuredClone(raw) as ManualHostConfig), feePaidByUser, underpaymentToleranceBps: tolerance as number };
}

/** readConfig loads bounded configuration before any network listener or provider command is constructed.
 * Financial identities and offer revisions come from this server-owned document. Secret values are
 * supplied separately through environment references and are never persisted back into the document.
 */
export async function readConfig(path: string): Promise<HostConfig> {
  const contents = await readFile(path);
  if (contents.byteLength > 64 * 1024) throw new RangeError('Payment configuration is too large');
  const value: unknown = JSON.parse(contents.toString('utf8'));
  if (value === null || typeof value !== 'object' || Array.isArray(value)) throw new TypeError('Invalid payment configuration');
  const raw = value as Record<string, unknown>;
  assertScope(raw['scope']);
  for (const field of ['producerNamespace', 'consumerId', 'paymentSchema', 'jobSchema', 'webhookEndpointId']) assertIdentifier(raw[field]);
  for (const field of ['paymentSchema', 'jobSchema']) {
    if (!schemaPattern.test(raw[field] as string)) throw new TypeError('Invalid payment schema');
  }
  if (raw['paymentSchema'] === raw['jobSchema'] || !Array.isArray(raw['offers']) || raw['offers'].length === 0 || raw['offers'].length > 16) {
    throw new TypeError('Invalid payment catalog or schema configuration');
  }
  if (typeof raw['callbackUrl'] !== 'string') throw new TypeError('Missing native evidence endpoint');
  privateEndpoint(raw['callbackUrl']);
  const applicationId = (raw['scope'] as PaymentScope).applicationId;
  if (!raw['offers'].every((offer) => validOffer(offer, applicationId, 'monthly'))) {
    throw new TypeError('Unsupported initial recurring offer profile');
  }
  if (raw['port'] !== undefined && (!Number.isSafeInteger(raw['port']) || Number(raw['port']) < 0 || Number(raw['port']) > 65535)) {
    throw new TypeError('Invalid payment listener port');
  }
  if (raw['hostname'] !== undefined && typeof raw['hostname'] !== 'string') throw new TypeError('Invalid payment listener address');
  if (raw['maxConcurrentMutations'] !== undefined && (!Number.isSafeInteger(raw['maxConcurrentMutations']) || Number(raw['maxConcurrentMutations']) < 1 || Number(raw['maxConcurrentMutations']) > 32)) {
    throw new TypeError('Invalid payment mutation ceiling');
  }
  if (raw['catchUpScan'] !== undefined) validateCatchUpConfig(raw['catchUpScan']);
  if (raw['planChanges'] !== undefined && typeof raw['planChanges'] !== 'boolean') throw new TypeError('Invalid plan change setting');
  const manual = raw['manual'] === undefined ? undefined : readManualConfig(raw['manual'], applicationId);
  if (manual !== undefined && (manual.paymentSchema === raw['paymentSchema'] || manual.jobSchema === raw['jobSchema'] ||
      manual.paymentSchema === raw['jobSchema'] || manual.jobSchema === raw['paymentSchema'])) {
    throw new TypeError('Manual payment schemas must be separate');
  }
  return { ...(structuredClone(raw) as HostConfig), ...(manual === undefined ? {} : { manual }) };
}

/** requiredEnvironment reads a required setting without placing its value in diagnostic messages. */
function requiredEnvironment(name: string): string {
  const value = process.env[name];
  if (value === undefined || value === '') throw new Error(`Missing ${name}`);
  return value;
}

/** manualScope composes the NOWPayments sandbox provider from its own four secret references.
 * The provider pins the sandbox API origin and refuses production scope; the runtime then keeps its
 * schemas, producer and credentials separate from the Paddle scope.
 */
async function manualScope(config: ManualHostConfig, namespace: HostNamespace): Promise<ManualScopeOptions> {
  // Loaded only for a configured manual scope, so a Paddle-only host never imports the NOWPayments adapter.
  const { createNowPaymentsSandboxProvider } = await import('@agent-teams/payments-nowpayments');
  const serviceSecret = requiredEnvironment('GETTOK_PAYMENTS_MANUAL_SERVICE_SECRET');
  const callbackSecret = requiredEnvironment('GETTOK_PAYMENTS_MANUAL_CALLBACK_SECRET');
  const provider = createNowPaymentsSandboxProvider(manualProviderOptions(config,
    requiredEnvironment('GETTOK_PAYMENTS_NOWPAYMENTS_API_KEY'), requiredEnvironment('GETTOK_PAYMENTS_NOWPAYMENTS_IPN_SECRET')));
  return { ...namespace, offers: config.offers, serviceSecret, callbackSecret, callbackUrl: config.callbackUrl, provider };
}

/** manualProviderOptions maps the read manual block onto the NOWPayments provider options. It is the
 * only place the fee payer and the shortfall tolerance reach the SDK, so a test can prove the resolved
 * collection policy is what the provider charges with; the SDK factory still enforces its ceiling.
 */
export function manualProviderOptions(config: ManualHostConfig, apiKey: string, ipnSecret: string): NowPaymentsSandboxOptions {
  return {
    scope: config.scope,
    apiKey,
    ipnCallbackUrl: config.ipnCallbackUrl,
    feePaidByUser: config.feePaidByUser,
    underpaymentToleranceBps: config.underpaymentToleranceBps,
    ...(config.simulatedSandboxCollection === undefined ? {} : { simulatedSandboxCollection: config.simulatedSandboxCollection }),
    webhook: { endpointId: config.webhookEndpointId, secret: ipnSecret },
  };
}

/** main runs explicit migrations or owns one enabled payment process until its resources drain.
 * Serving requires distinct command and callback credentials and a configured provider webhook. The
 * migration command uses a separate database reference and requires no provider credentials. Shutdown
 * signals share one physical cleanup so a second signal cannot close a pool still used by accepted work.
 * SDK lifecycle errors remain failures; startup never promotes missing configuration to a successful
 * payment or creates native allowance outside the authenticated evidence-consumer transaction.
 */
export async function main(args = process.argv.slice(2)): Promise<void> {
  const command = args[0] ?? 'serve';
  if (command !== 'serve' && command !== 'migrate') throw new Error('Expected serve or migrate');
  if (command === 'serve' && process.env['GETTOK_PAYMENTS_ENABLE'] !== 'true') throw new Error('Payment host is disabled');
  const config = await readConfig(requiredEnvironment('GETTOK_PAYMENTS_CONFIG'));
  const connectionString = requiredEnvironment(command === 'migrate' ? 'GETTOK_PAYMENTS_MIGRATION_DATABASE_URL' : 'GETTOK_PAYMENTS_DATABASE_URL');
  const serviceSecret = command === 'serve' ? requiredEnvironment('GETTOK_PAYMENTS_SERVICE_SECRET') : '';
  const callbackSecret = command === 'serve' ? requiredEnvironment('GETTOK_PAYMENTS_CALLBACK_SECRET') : '';
  const apiKey = command === 'serve' ? requiredEnvironment('GETTOK_PAYMENTS_PADDLE_API_KEY') : '';
  const webhookSecret = command === 'serve' ? requiredEnvironment('GETTOK_PAYMENTS_WEBHOOK_SECRET') : '';
  if (command === 'serve' && (!validSecret(serviceSecret) || !validSecret(callbackSecret) || serviceSecret === callbackSecret)) {
    throw new Error('Payment command and callback credentials must be valid and distinct');
  }
  const pool = new Pool({ connectionString, max: 6, connectionTimeoutMillis: 10_000 });
  pool.on('error', () => process.stderr.write('Payment database connection unavailable\n'));
  const database = createNodePostgresPaymentDatabase(pool);
  const hostNamespace = (owner: Pick<HostConfig, 'paymentSchema' | 'jobSchema' | 'scope' | 'producerNamespace' | 'consumerId'>): HostNamespace => ({
    database,
    paymentSchema: owner.paymentSchema,
    jobSchema: owner.jobSchema,
    scope: owner.scope,
    producerNamespace: owner.producerNamespace,
    consumerId: owner.consumerId,
    onError() {
      process.stderr.write('Payment worker requires reconciliation\n');
    },
  });
  const namespace = hostNamespace(config);
  if (command === 'migrate') {
    try {
      if (config.manual !== undefined) validateManualNamespace(namespace, hostNamespace(config.manual));
      await migrateHost(namespace);
      if (config.manual !== undefined) await migrateHost(hostNamespace(config.manual));
    } finally {
      // Migration has no accepted request workers, so its borrowed pool closes after the explicit schema operation completes or fails.
      await pool.end();
    }
    return;
  }
  const manual = config.manual === undefined ? undefined : await manualScope(config.manual, hostNamespace(config.manual)).catch(async (error: unknown) => {
    await pool.end();
    throw error;
  });
  const host = await startRuntime({
    ...namespace,
    offers: config.offers,
    serviceSecret,
    callbackSecret,
    callbackUrl: config.callbackUrl,
    paddle: { apiKey, apiVersion: 1, webhook: { endpointId: config.webhookEndpointId, secret: webhookSecret, apiVersion: 1 } },
    ...(config.hostname === undefined ? {} : { hostname: config.hostname }),
    ...(config.port === undefined ? {} : { port: config.port }),
    ...(config.maxConcurrentMutations === undefined ? {} : { maxConcurrentMutations: config.maxConcurrentMutations }),
    ...(config.planChanges === true ? { planChanges: true } : {}),
    ...(manual === undefined ? {} : { manual }),
  }).catch(async (error: unknown) => {
    // Completed startup cleanup releases the borrowed pool; unresolved physical
    // drains retain it so accepted operations cannot observe premature closure.
    if (!(error instanceof RuntimeStartupError)) await pool.end();
    throw error;
  });
  process.stdout.write(`Payment host listening on port ${host.port}\n`);
  // Without periodic windows, a completed payment whose event was not yet listed
  // when its immediate webhook scan ran stays incomplete until an operator scan.
  const stopCatchUp = config.catchUpScan === undefined || host.scans === undefined
    ? undefined
    : startCatchUpScans(config.catchUpScan, host.scans, (line) => process.stderr.write(line));
  if (stopCatchUp === undefined) process.stderr.write('Periodic catch-up scans are disabled; schedule operator scans for delayed events\n');
  await new Promise<void>((resolve, reject) => {
    let shuttingDown: Promise<void> | undefined;
    const shutdown = (): void => {
      // Share termination work so later signals cannot close a database pool while accepted native callbacks still depend on it.
      shuttingDown ??= (async () => {
        await stopCatchUp?.();
        await host.close();
        await pool.end();
        process.removeListener('SIGTERM', shutdown);
        process.removeListener('SIGINT', shutdown);
      })();
      void shuttingDown.then(resolve, reject);
    };
    process.on('SIGTERM', shutdown);
    process.on('SIGINT', shutdown);
  });
}

if (process.argv[1] !== undefined && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  void main().catch((error: unknown) => {
    // Other failures may carry configuration or provider detail, so only this fixed refusal is printed verbatim.
    if (error instanceof ProviderUnavailableError) process.stderr.write(`${error.message}\n`);
    process.stderr.write('Payment host failed; inspect configuration and retained SDK work\n');
    process.exitCode = 1;
  });
}

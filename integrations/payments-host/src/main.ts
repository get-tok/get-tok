import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { Pool } from 'pg';
import { assertIdentifier, assertScope } from '@agent-teams/payments-core';
import type { OfferSnapshot, PaymentScope } from '@agent-teams/payments-core';
import { createNodePostgresPaymentDatabase } from '@agent-teams/payments-postgres/node-postgres';
import { startCatchUpScans, validateCatchUpConfig } from './catch-up.js';
import type { CatchUpScanConfig } from './catch-up.js';
import { migrateHost, startRuntime, RuntimeStartupError } from './runtime.js';
import type { HostNamespace } from './runtime.js';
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
// enablement or credentials fails before any payment dispatch. Configuration
// and provider failures are reported without printing secret values or raw
// financial payloads to process output.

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
}>;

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
    if (!/^[a-z][a-z0-9_]{0,47}$/u.test(raw[field] as string)) throw new TypeError('Invalid payment schema');
  }
  if (raw['paymentSchema'] === raw['jobSchema'] || !Array.isArray(raw['offers']) || raw['offers'].length === 0 || raw['offers'].length > 16) {
    throw new TypeError('Invalid payment catalog or schema configuration');
  }
  if (typeof raw['callbackUrl'] !== 'string') throw new TypeError('Missing native evidence endpoint');
  privateEndpoint(raw['callbackUrl']);
  for (const offer of raw['offers']) {
    if (offer === null || typeof offer !== 'object' || Array.isArray(offer)) throw new TypeError('Invalid payment offer');
    for (const field of ['applicationId', 'offerId', 'version', 'policyVersion']) assertIdentifier(Reflect.get(offer, field));
    if (offer.applicationId !== raw['scope'].applicationId || offer.profile !== 'monthly' ||
        offer.currency !== 'USD' || offer.allowZeroTotal !== false || !Array.isArray(offer.lines) ||
        offer.lines.length !== 1 || offer.lines[0]?.quantity !== 1) {
      throw new TypeError('Unsupported initial recurring offer profile');
    }
    assertIdentifier(offer.lines[0].providerPriceRef);
    assertIdentifier(offer.lines[0].benefitSlotId);
  }
  if (raw['port'] !== undefined && (!Number.isSafeInteger(raw['port']) || Number(raw['port']) < 0 || Number(raw['port']) > 65535)) {
    throw new TypeError('Invalid payment listener port');
  }
  if (raw['hostname'] !== undefined && typeof raw['hostname'] !== 'string') throw new TypeError('Invalid payment listener address');
  if (raw['maxConcurrentMutations'] !== undefined && (!Number.isSafeInteger(raw['maxConcurrentMutations']) || Number(raw['maxConcurrentMutations']) < 1 || Number(raw['maxConcurrentMutations']) > 32)) {
    throw new TypeError('Invalid payment mutation ceiling');
  }
  if (raw['catchUpScan'] !== undefined) validateCatchUpConfig(raw['catchUpScan']);
  return structuredClone(raw) as HostConfig;
}

/** requiredEnvironment reads a required setting without placing its value in diagnostic messages. */
function requiredEnvironment(name: string): string {
  const value = process.env[name];
  if (value === undefined || value === '') throw new Error(`Missing ${name}`);
  return value;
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
  const namespace: HostNamespace = {
    database: createNodePostgresPaymentDatabase(pool),
    paymentSchema: config.paymentSchema,
    jobSchema: config.jobSchema,
    scope: config.scope,
    producerNamespace: config.producerNamespace,
    consumerId: config.consumerId,
    onError() {
      process.stderr.write('Payment worker requires reconciliation\n');
    },
  };
  if (command === 'migrate') {
    try {
      await migrateHost(namespace);
    } finally {
      // Migration has no accepted request workers, so its borrowed pool closes after the explicit schema operation completes or fails.
      await pool.end();
    }
    return;
  }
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
  void main().catch(() => {
    process.stderr.write('Payment host failed; inspect configuration and retained SDK work\n');
    process.exitCode = 1;
  });
}

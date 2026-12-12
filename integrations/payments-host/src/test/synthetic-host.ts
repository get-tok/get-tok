import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { createHmac, randomBytes } from 'node:crypto';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:https';
import { dirname, isAbsolute, join } from 'node:path';
import { promisify } from 'node:util';
import { Pool } from 'pg';
import { MockAgent, getGlobalDispatcher, install, setGlobalDispatcher } from 'undici';
import { eventFixture, paddleIds, responseFixture, subscriptionFixture, transactionFixture } from '@agent-teams/payments-paddle/testing';
import type { FixtureObject } from '@agent-teams/payments-paddle/testing';
import type { OfferSnapshot, PaymentScope } from '@agent-teams/payments-core';
import { createNodePostgresPaymentDatabase } from '@agent-teams/payments-postgres/node-postgres';
import { migrateHost, startRuntime } from '../runtime.js';

// synthetic-host.ts launches the real payment host for the joined native
// application scenario. The official SDK receives synthetic Paddle responses,
// and a real isolated HTTPS checkout page sends signed provider events after
// explicit confirmation. No fixture operation inserts a paid grant or receipt.
//
// All state belongs to a disposable loopback test database and a private
// temporary directory. Startup writes connection metadata and separate secrets
// to one exclusive mode-0600 file; process output contains only its path. A
// fresh temporary certificate preserves the SDK's HTTPS checkout requirement.
// The isolated browser test must trust this certificate explicitly. Normal
// product transports, provider validation and native payment ownership remain intact.

/** SyntheticCheckout retains one provider transaction and its original repeatable confirmation events. */
type SyntheticCheckout = { intentId: string; transactionRef: string; subscriptionRef: string; eventRef: string;
  token: string; completed: boolean; canceled: boolean; confirmation?: Promise<void>; version: string };

/** These fixed bounds match the joined synthetic price envelope without widening production configuration or native admission rules. */
const execute = promisify(execFile);
const required = (name: string): string => {
  const value = process.env[name];
  if (!value) throw new Error(`Missing ${name}`);
  return value;
};
assert.equal(process.env['GETTOK_NATIVE_PAYMENT_SYNTHETIC'], 'true', 'Explicit synthetic fixture enablement required');
const databaseUrl = required('GETTOK_PAYMENTS_TEST_DATABASE_URL');
const database = new URL(databaseUrl);
assert.equal(database.hostname, '127.0.0.1');
assert.ok(database.pathname.endsWith('_test'));
const callbackOrigin = new URL(required('GETTOK_NATIVE_E2E_CALLBACK_ORIGIN'));
assert.equal(callbackOrigin.protocol, 'http:');
assert.equal(callbackOrigin.hostname, '127.0.0.1');
assert.equal(callbackOrigin.pathname, '/');
const readyFile = required('GETTOK_NATIVE_E2E_PAYMENT_READY_FILE');
assert.ok(isAbsolute(readyFile));
const groupId = Number(required('GETTOK_NATIVE_E2E_GROUP_ID'));
// secondaryGroupId adds a second route to the same normally purchased allowance.
const secondaryGroupId = Number(required('GETTOK_NATIVE_E2E_SECONDARY_GROUP_ID'));
const planId = Number(required('GETTOK_NATIVE_E2E_PLAN_ID'));
assert.ok(Number.isSafeInteger(groupId) && groupId > 0 && Number.isSafeInteger(planId) && planId > 0);
assert.ok(Number.isSafeInteger(secondaryGroupId) && secondaryGroupId > 0 && secondaryGroupId !== groupId);
const directory = await mkdtemp(join(dirname(readyFile), 'native-payment-fixture-'));
const serviceSecret = randomBytes(32).toString('base64url');
const callbackSecret = randomBytes(32).toString('base64url');
const webhookSecret = randomBytes(32).toString('base64url');
const scope: PaymentScope = { applicationId: 'native-test', provider: 'paddle', paymentAccountId: 'merchant-fixture', environment: 'sandbox' };
const offer: OfferSnapshot = { applicationId: scope.applicationId, offerId: 'native-synthetic-monthly-v1', version: '1', policyVersion: 'q4a-synthetic-1',
  profile: 'monthly', currency: 'USD', allowZeroTotal: false, lines: [{ providerPriceRef: paddleIds.price, benefitSlotId: 'native_allowance', quantity: 1 }] };
const now = new Date();
const period = { starts_at: new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1)).toISOString(),
  ends_at: new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth()+1, 1)).toISOString() };
const checkouts = new Map<string,SyntheticCheckout>();
const pool = new Pool({ connectionString: databaseUrl, max: 6 });
const previousDispatcher = getGlobalDispatcher();
install();
const mock = new MockAgent();
mock.disableNetConnect();
mock.enableNetConnect(/^127\.0\.0\.1(?::|$)/u);
setGlobalDispatcher(mock);
const api = mock.get('https://sandbox-api.paddle.com');
let host: Awaited<ReturnType<typeof startRuntime>> | undefined;
let checkoutOrigin = '';
let checkoutServer: ReturnType<typeof createServer> | undefined;
let wroteReady = false;

/** transaction preserves official fixture shape while using this checkout's exact current paid interval and original SDK intent. */
function transaction(item: SyntheticCheckout, paid: boolean): FixtureObject {
  const value = transactionFixture({ id: item.transactionRef, intentId: item.intentId, applicationId: scope.applicationId,
    status: paid ? 'completed' : 'ready', subscriptionRef: paid ? item.subscriptionRef : null,
    customerRef: paid ? paddleIds.customer : null, version: item.version });
  value['billing_period'] = period;
  value['created_at'] = item.version;
  value['billed_at'] = item.version;
  value['checkout'] = { url: `${checkoutOrigin}/checkout/${item.token}` };
  return value;
}

/** subscription exposes a known monthly lifecycle without independently proving payment or granting quota. */
function subscription(item: SyntheticCheckout): FixtureObject {
  const value = subscriptionFixture({ status: 'active', scheduled: item.canceled, version: item.version });
  value['id'] = item.subscriptionRef;
  value['current_billing_period'] = period;
  value['next_billed_at'] = period.ends_at;
  if (item.canceled) value['scheduled_change'] = { action: 'cancel', effective_at: period.ends_at, resume_at: null };
  return value;
}

/** emit admits a signed synthetic event through the real host's durable webhook boundary.
 * Stable event identities make repeated browser confirmation harmless. Native paid effects still require
 * the SDK's ordinary reduction and original canonical evidence delivery to the real application.
 */
async function emit(type: string, data: FixtureObject, eventId: string): Promise<void> {
  assert.ok(host);
  const event = eventFixture(type, data, eventId);
  event['occurred_at'] = data['updated_at'];
  const body = JSON.stringify(event);
  const ts = Math.floor(Date.now()/1000);
  const signature = `ts=${ts};h1=${createHmac('sha256',webhookSecret).update(`${ts}:${body}`).digest('hex')}`;
  const response = await fetch(`http://127.0.0.1:${host.port}/webhooks/paddle`, { method: 'POST',
    signal: AbortSignal.timeout(10_000), headers: { 'content-type': 'application/json', 'paddle-signature': signature }, body });
  assert.equal(response.status, 200, 'Synthetic event was not durably admitted');
  await response.arrayBuffer();
}

/** confirm preserves one provider completion across repeated or interrupted browser requests.
 * Only successful durable intake completes the synthetic checkout. A failed attempt keeps its exact
 * transaction and event identifiers for retry without changing any native order or paid grant directly.
 */
async function confirm(item: SyntheticCheckout): Promise<void> {
  if (item.completed) return;
  item.confirmation ??= (async () => {
    await emit('transaction.completed', transaction(item, true), item.eventRef);
    await emit('subscription.created', subscription(item), `evt_${String(Number(item.transactionRef.slice(4))+1_000_000).padStart(26,'0')}`);
    item.completed = true;
  })().catch((error: unknown) => { delete item.confirmation; throw error; });
  await item.confirmation;
}

/** main starts actual SDK custody and a synthetic browser confirmation owner.
 * The parent seeds only ordinary account, routing and plan records and supplies their identifiers.
 * Readiness is published privately after both listeners open; shutdown drains accepted SDK work before
 * closing its borrowed pool and deleting only this fixture's temporary certificate and secret files.
 */
async function main(): Promise<void> {
  const keyFile = join(directory, 'localhost-key.pem');
  const certFile = join(directory, 'localhost-cert.pem');
  await execute('openssl', ['req','-x509','-newkey','rsa:2048','-nodes','-sha256','-days','1','-subj','/CN=localhost',
    '-addext','subjectAltName=IP:127.0.0.1,DNS:localhost','-keyout',keyFile,'-out',certFile]);
  checkoutServer = createServer({ key: await readFile(keyFile), cert: await readFile(certFile) }, (request, response) => {
    void (async () => {
      const token = new URL(request.url ?? '/', 'https://localhost').pathname.slice('/checkout/'.length);
      const item = checkouts.get(token);
      if (!request.url?.startsWith('/checkout/') || !item || (request.method !== 'GET' && request.method !== 'POST')) {
        response.writeHead(404); response.end(); return;
      }
      if (request.method === 'POST') await confirm(item);
      response.writeHead(200, { 'content-type':'text/html; charset=utf-8', 'cache-control':'no-store',
        'content-security-policy':"default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'" });
      response.end(`<!doctype html><html><head><title>Synthetic payment</title></head><body><main><h1>Native GetTok synthetic checkout</h1>`+
        `<p>USD10 monthly allowance. This isolated test makes no real charge.</p>`+
        (item.completed ? `<p>Synthetic payment confirmed.</p><a href="${callbackOrigin.origin}/subscriptions">Return to GetTok</a>` :
          `<form method="post"><button type="submit" data-testid="native-synthetic-confirm">Confirm synthetic payment</button></form>`)+`</main></body></html>`);
    })().catch(() => { response.writeHead(503); response.end('Synthetic confirmation pending; retry the same checkout.'); });
  });
  checkoutServer.requestTimeout = 15_000;
  await new Promise<void>((resolve) => checkoutServer!.listen(0, '127.0.0.1', resolve));
  const address = checkoutServer.address();
  assert.ok(address !== null && typeof address !== 'string');
  checkoutOrigin = `https://127.0.0.1:${address.port}`;
  api.intercept({ path: /^\/transactions\??$/u, method: 'POST' }).reply((request) => {
    const command = JSON.parse(String(request.body)) as { custom_data: { payments: { intentId: string } } };
    const number = checkouts.size+1;
    const item: SyntheticCheckout = { intentId: command.custom_data.payments.intentId, transactionRef: `txn_${String(number).padStart(26,'0')}`,
      subscriptionRef: `sub_${String(number).padStart(26,'0')}`, eventRef: `evt_${String(number).padStart(26,'0')}`,
      token: randomBytes(32).toString('base64url'), completed: false, canceled: false, version: new Date().toISOString() };
    checkouts.set(item.token, item);
    return { statusCode: 201, data: responseFixture(transaction(item, false)) };
  }).persist();
  api.intercept({ path: /^\/transactions\/txn_[a-z0-9]+\??$/u, method: 'GET' }).reply((request) => {
    const id = request.path.split('?')[0]?.split('/')[2];
    const item = [...checkouts.values()].find((value) => value.transactionRef === id);
    return item ? { statusCode: 200, data: responseFixture(transaction(item, item.completed)) } : { statusCode: 404, data: {} };
  }).persist();
  api.intercept({ path: /^\/subscriptions\/sub_[a-z0-9]+\??$/u, method: 'GET' }).reply((request) => {
    const id = request.path.split('?')[0]?.split('/')[2];
    const item = [...checkouts.values()].find((value) => value.subscriptionRef === id);
    return item ? { statusCode: 200, data: responseFixture(subscription(item)) } : { statusCode: 404, data: {} };
  }).persist();
  api.intercept({ path: /^\/subscriptions\/sub_[a-z0-9]+\/cancel\??$/u, method: 'POST' }).reply((request) => {
    const id = request.path.split('?')[0]?.split('/')[2];
    const item = [...checkouts.values()].find((value) => value.subscriptionRef === id);
    const command = JSON.parse(String(request.body)) as { effective_from?: string };
    if (!item || command.effective_from !== 'next_billing_period') return { statusCode: 400, data: {} };
    item.canceled = true;
    item.version = new Date().toISOString();
    return { statusCode: 200, data: responseFixture(subscription(item)) };
  }).persist();
  const producerNamespace = `native-joined-${planId}-${groupId}`;
  const consumerId = 'gettok-native';
  const namespace = { database: createNodePostgresPaymentDatabase(pool), scope, producerNamespace, consumerId,
    paymentSchema: 'native_joined_payments', jobSchema: 'native_joined_jobs', onError() { process.stderr.write('Synthetic payment delivery remains pending\n'); } };
  await migrateHost(namespace);
  host = await startRuntime({ ...namespace, offers: [offer], serviceSecret, callbackSecret,
    callbackUrl: callbackOrigin.origin + '/internal/payments/evidence', paddle: { apiKey: 'synthetic-never-valid-key', apiVersion: 1,
      webhook: { endpointId: 'native-joined-synthetic', secret: webhookSecret, apiVersion: 1 } } });
  const catalogFile = join(directory, 'native-catalog.json');
  const model = process.env['GETTOK_NATIVE_E2E_MODEL_ID'] ?? 'gpt-5.1';
  await writeFile(catalogFile, JSON.stringify([{ planId, offer, expectedMinorUnits: '1000', allowanceUsd: 10, terms: {
    planName: 'Native synthetic monthly', offerId: offer.offerId, offerVersion: offer.version, policyVersion: offer.policyVersion,
    // Both UI profiles spend this one paid allowance at the same synthetic tariff.
    groupIds: [groupId, secondaryGroupId], groupRates: { [String(groupId)]: 1, [String(secondaryGroupId)]: 1 }, models: [model],
    // Working turns retain MCP tool schemas and prior conversation after restart.
    // Match the full synthetic Desktop qualification ceiling without changing production terms.
    maxInputBytes: 262144, maxOutputTokens: 32000, maxAccepted: 2, maxRequestCostUsd: 263,
  } }]), { mode: 0o600, flag: 'wx' });
  await writeFile(readyFile, JSON.stringify({ hostUrl: `http://127.0.0.1:${host.port}`, catalogFile,
    serviceSecret, callbackSecret, offerId: offer.offerId, scope, producerNamespace, consumerId, checkoutOrigin,
    certificateFile: certFile, period }), { mode: 0o600, flag: 'wx' });
  wroteReady = true;
  process.stdout.write(`NATIVE_PAYMENT_HOST_READY ${readyFile}\n`);
  await new Promise<void>((resolve) => {
    const stop = (): void => { process.removeListener('SIGTERM', stop); process.removeListener('SIGINT', stop); resolve(); };
    process.on('SIGTERM', stop);
    process.on('SIGINT', stop);
  });
}

try {
  await main();
} finally {
  // Close browser admission before joining accepted SDK work. The private pool
  // remains available throughout the drain; no normal product state is deleted.
  if (checkoutServer !== undefined) await new Promise<void>((resolve, reject) => checkoutServer!.close((error) => error ? reject(error) : resolve()));
  if (host !== undefined) await host.close();
  await pool.end();
  setGlobalDispatcher(previousDispatcher);
  await mock.close();
  if (wroteReady) await rm(readyFile);
  await rm(directory, { recursive: true, force: true });
}

import assert from 'node:assert/strict';
import { spawn, execFile } from 'node:child_process';
import { createHash, createHmac, randomUUID } from 'node:crypto';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { setTimeout } from 'node:timers/promises';
import { promisify } from 'node:util';
import { test } from 'node:test';
import { Pool } from 'pg';
import { MockAgent, getGlobalDispatcher, install, setGlobalDispatcher } from 'undici';
import { createNowPaymentsProvider, createNowPaymentsSandboxProvider, verifySandboxIpn } from '@agent-teams/payments-nowpayments';
import { adjustmentFixture, eventFixture, fixturePeriod, responseFixture, transactionFixture } from '@agent-teams/payments-paddle/testing';
import { createPostgresPaymentStore, PaymentRecoveryBlockedError, recoveryCheckpointDigest } from '@agent-teams/payments-postgres';
import { inputRoutes } from '@agent-teams/payments-core/store';
import type { PaymentRecoverySession, RecoveryCheckpoint } from '@agent-teams/payments-postgres';
import type { OfferSnapshot, PaymentScope } from '@agent-teams/payments-core';
import { createNodePostgresPaymentDatabase } from '@agent-teams/payments-postgres/node-postgres';
import { migrateHost, openRecovery, startRuntime } from '../runtime.js';
import type { HostNamespace } from '../runtime.js';

// service.integration.test.ts qualifies the installed service through actual
// Go HTTP commands, Paddle recurring and NOWPayments fixed-quote decoding, SDK
// PostgreSQL workers and native financial commits. Synthetic provider responses
// stay inside intercepted transports; no external credentials or real charges are used.
//
// Both owners run beside a disposable PostgreSQL primary. Complete owner dumps
// model independent restore under an explicit stopped-and-drained deployment
// fence. Public SDK recovery APIs compare native owner exports and backfill
// original immutable messages. These logical database restores do not qualify
// production WAL archives, physical PITR, high availability or live billing.

/** These credentials and identifiers are isolated synthetic process inputs, never deployed application or provider secrets. */
const bridgeSecret = 'synthetic-native-bridge-secret-000000000000';
const callbackSecret = 'synthetic-native-callback-secret-000000000';
const serviceSecret = 'synthetic-native-service-secret-0000000000';
const webhookSecret = 'synthetic-native-paddle-webhook-secret';
const manualServiceSecret = 'synthetic-native-manual-service-secret-0000000000';
const manualCallbackSecret = 'synthetic-native-manual-callback-secret-0000000000';
const manualWebhookSecret = 'synthetic-nowpayments-webhook-secret-0000000000';
const consumerId = 'gettok-native';
const audit = { actorId: 'synthetic-operator', auditRef: 'qualification-independent-restore', reason: 'Compare original owner custody while actual runtime ingress is stopped' };
const execute = promisify(execFile);

/** Mirrors recursive NOWPayments object-key ordering independently so the joined fixture covers nested fee fields. */
function sortIpnValue(value: unknown): unknown {
  if (Array.isArray(value)) {
    throw new Error('NOWPayments synthetic IPN arrays remain unqualified');
  }
  if (typeof value === 'object' && value !== null) {
    const record = value as Record<string, unknown>;
    const keys = Object.keys(record);
    if (keys.some((key) => !/^[a-z][A-Za-z0-9_]*$/u.test(key))) {
      throw new Error('Unsupported NOWPayments synthetic IPN key');
    }
    return Object.fromEntries(keys.sort().map((key) => [key, sortIpnValue(record[key])]));
  }
  return value;
}

/** BridgeInfo identifies the native order retained before any SDK provider dispatch. */
type BridgeInfo = { url: string; scope: PaymentScope; producerNamespace: string; offer: OfferSnapshot; buyerId: string; requestKey: string };
/** NativeState contains independently read persisted financial effects and delivery observations. */
type NativeState = {
  grants: number;
  heldGrants: number; // currently held grants
  orders: number;
  receipts: number;
  cycles: { id: string; startsAt: string; endsAt: string }[];
  sdkIntentId: string;
  bindingId: string;
  state: string;
  deliveries: number;
  appliedDeliveries: number;
  lostAck: boolean;
};
/** NativeExport retains original SDK bytes and their native custody disposition through the owner export capability. */
type NativeExport = { messageId: string; bodyDigest: string; bodyBase64: string; purchaseKey: string; disposition: string; reason: string };

/** bridgeCall sends one bounded private test control to the real Go owner process.
 * These controls never synthesize grants or producer messages. Payment mutation enters the Go facade,
 * and original evidence enters NativeStore.Receive before any positive financial assertion is read.
 */
async function bridgeCall<T>(info: BridgeInfo, path: string, body?: unknown): Promise<T> {
  const response = await fetch(info.url + path, { method: body === undefined ? 'GET' : 'POST',
    signal: AbortSignal.timeout(15_000), headers: { authorization: `Bearer ${bridgeSecret}`, 'content-type': 'application/json' },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }) });
  const raw = await response.text();
  assert.equal(response.status, 200, raw);
  return JSON.parse(raw) as T;
}

/** startBridge launches the actual Go test binary under the same disposable database process tree.
 * Its profile selects recurring Paddle or one-time NOWPayments. Readiness contains native identities without
 * credentials, while parent cleanup joins the process before removing fixture archives. A live sandbox run
 * opts the Go owner into simulated collection, because GetTok never trusts the host's simulation flag alone.
 */
async function startBridge(binary: string, profile: 'monthly' | 'one_time' = 'monthly', simulatedCollection = false) {
  const child = spawn(binary, ['-test.run=^TestNativePaymentsServiceBridge$'], {
    env: {
      ...process.env, GETTOK_NATIVE_SERVICE_BRIDGE: 'true', GETTOK_NATIVE_SERVICE_BRIDGE_PROFILE: profile,
      ...(simulatedCollection ? { GETTOK_NATIVE_SERVICE_BRIDGE_SIMULATED_COLLECTION: 'true' } : {}),
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const lines = createInterface({ input: child.stdout });
  let diagnostic = '';
  child.stderr.on('data', (data: Buffer) => { diagnostic = (diagnostic + data.toString()).slice(-16_384); });
  const exited = new Promise<number | null>((resolve, reject) => { child.once('error', reject); child.once('exit', resolve); });
  const ready = new Promise<BridgeInfo>((resolve, reject) => {
    lines.on('line', (line) => {
      if (line.startsWith('NATIVE_BRIDGE ')) resolve(JSON.parse(line.slice(14)) as BridgeInfo);
      else diagnostic = (diagnostic + line + '\n').slice(-16_384);
    });
    void exited.then((code) => reject(new Error(`Native bridge exited before readiness: ${code}; ${diagnostic}`)), reject);
  });
  const readiness = new AbortController();
  let info: BridgeInfo;
  try {
    info = await Promise.race([ready, setTimeout(15_000, undefined, { signal: readiness.signal }).then(() => { throw new Error('Native bridge readiness timed out'); })]);
  } catch (error) {
    child.kill('SIGTERM');
    throw error;
  } finally {
    readiness.abort();
  }
  return { info, async close() {
    // Graceful bridge termination follows stopped SDK callbacks, retaining every accepted SQL transaction until its handler finishes.
    try { await bridgeCall(info, '/shutdown', {}); } catch { child.kill('SIGTERM'); }
    const code = await exited;
    lines.close();
    assert.equal(code, 0, diagnostic);
  } };
}

/** emulateProviderTransports installs one MockAgent for both provider sandbox origins while allowing only loopback calls to the Go bridge.
 * It snapshots the existing fetch-related global descriptors and dispatcher before replacing them, then exposes separate provider pools for precise request assertions.
 * Close restores the dispatcher before closing the agent and restores every prior descriptor in a finally block, so a failed agent shutdown cannot leak mocked network behavior into later tests.
 */
function emulateProviderTransports() {
  const names = ['fetch', 'Headers', 'Response', 'Request', 'FormData', 'WebSocket', 'CloseEvent', 'ErrorEvent', 'MessageEvent', 'EventSource'] as const;
  const descriptors = names.map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)] as const);
  const previous = getGlobalDispatcher();
  install();
  const agent = new MockAgent();
  agent.disableNetConnect();
  agent.enableNetConnect(/^127\.0\.0\.1(?::|$)/u);
  setGlobalDispatcher(agent);
  return {
    paddle: agent.get('https://sandbox-api.paddle.com'),
    nowpayments: agent.get('https://api-sandbox.nowpayments.io'),
    async close() {
      try {
        setGlobalDispatcher(previous);
        await agent.close();
      } finally {
        for (const [name, descriptor] of descriptors) {
          if (descriptor !== undefined) Object.defineProperty(globalThis, name, descriptor);
          else Reflect.deleteProperty(globalThis, name);
        }
      }
    },
  };
}

/** waitState observes actual native commits under a bounded SDK retry deadline.
 * It never mutates allowance or receipts to make progress. Timeout diagnostics retain the last owned
 * state so a missing publication, delayed retry or rejected fact remains a concrete failed assertion.
 */
async function waitState(info: BridgeInfo, predicate: (state: NativeState) => boolean, timeout = 50_000): Promise<NativeState> {
  const deadline = Date.now() + timeout;
  let state = await bridgeCall<NativeState>(info, '/state');
  while (!predicate(state) && Date.now() < deadline) {
    await setTimeout(200);
    state = await bridgeCall<NativeState>(info, '/state');
  }
  assert.ok(predicate(state), JSON.stringify(state));
  return state;
}

/** waitExports polls the Go owner's retained receipts until predicate accepts them or the timeout ends. */
async function waitExports(info: BridgeInfo, predicate: (receipts: NativeExport[]) => boolean, timeout = 150_000): Promise<NativeExport[]> {
  const deadline = Date.now() + timeout;
  let receipts = await bridgeCall<NativeExport[]>(info, '/exports');
  while (!predicate(receipts) && Date.now() < deadline) {
    await setTimeout(200);
    receipts = await bridgeCall<NativeExport[]>(info, '/exports');
  }
  assert.ok(predicate(receipts), JSON.stringify(receipts.map((receipt) => [receipt.purchaseKey, receipt.disposition, receipt.reason])));
  return receipts;
}

/** nativeCheckpoints verifies original raw-byte digests while translating only public checkpoint metadata.
 * Rolling manifest checksums remain calculated by the SDK's public recovery helper. This export includes
 * held and observed receipts as well as applied facts, so native custody cannot silently lose history.
 */
async function nativeCheckpoints(info: BridgeInfo): Promise<RecoveryCheckpoint[]> {
  const exported = await bridgeCall<NativeExport[]>(info, '/exports');
  return exported.map((receipt) => {
    const raw = Buffer.from(receipt.bodyBase64, 'base64');
    assert.equal(createHash('sha256').update(raw).digest('hex'), receipt.bodyDigest);
    const evidence = JSON.parse(raw.toString('utf8')) as { aggregate: RecoveryCheckpoint['aggregate']; revision: number };
    return { messageId: receipt.messageId, bodyDigest: receipt.bodyDigest, aggregate: evidence.aggregate, revision: evidence.revision };
  });
}

/** registerNativeManifest supplies a complete owner export to the public SDK comparison gate.
 * The native test owner is externally fenced while exporting. Missing producer bodies therefore become
 * durable blocked recovery state instead of being repaired by an invented replacement message.
 */
async function registerNativeManifest(admin: Awaited<ReturnType<typeof openRecovery>>, session: PaymentRecoverySession, checkpoints: RecoveryCheckpoint[]) {
  const manifest = { exportRef: 'native-public-receipt-export', ownerAuditRef: 'native-complete-owner-reviewed',
    checkpointCount: checkpoints.length, checkpointDigest: recoveryCheckpointDigest(checkpoints), externalEffectsReviewRef: 'native-grants-orders-receipts-reviewed' };
  session = await admin.startConsumerVerification(session.sessionId, session.revision, consumerId, manifest, audit);
  if (checkpoints.length > 0) session = await admin.verifyConsumerPage(session.sessionId, session.revision, consumerId, checkpoints, audit);
  return session;
}

/** requiredRecoveryScans completes bounded public checks without issuing a provider mutation.
 * Archive review explicitly identifies the qualification's logical dump scope and its physical recovery
 * limits. The SDK still refuses resume whenever a required manifest or restored-consumer backfill is incomplete.
 */
async function requiredRecoveryScans(admin: Awaited<ReturnType<typeof openRecovery>>, initial: PaymentRecoverySession) {
  let session = initial;
  for (let page = 0; session.producerScan.status === 'pending' && page < 10; page++) session = await admin.scanProducerHistory(session.sessionId, session.revision, 100, audit);
  for (let page = 0; session.uncertaintyScan.status === 'pending' && page < 10; page++) session = await admin.scanUncertainOperations(session.sessionId, session.revision, 100, audit);
  return admin.reviewArchives(session.sessionId, session.revision, {
    auditRef: 'isolated-complete-dump-review', sources: ['native-owner-pg-dump', 'payment-owner-pg-dump', 'native-original-receipt-export'],
    limitations: 'Disposable logical complete-owner dumps only; no production PITR, WAL archive, HA, real Paddle billing or external fulfillment qualification',
  }, audit);
}

// The installed service uses real SDK custody and native financial transactions.
// Independent owner rollback must either replay the same effect identity or remain durably fenced without another provider mutation.
await test('actual SDK and Go owner retain lost ACK, consumer replay and producer-restore fence', {
  skip: process.env['GETTOK_NATIVE_SERVICE_BINARY'] === undefined,
  timeout: 300_000,
}, async (t) => {
  const binary = process.env['GETTOK_NATIVE_SERVICE_BINARY'];
  const connectionString = process.env['GETTOK_PAYMENTS_TEST_DATABASE_URL'];
  const nativeConnectionString = process.env['GETTOK_NATIVE_DATABASE_URL'];
  const postgres = process.env['GETTOK_POSTGRES_BIN'];
  assert.ok(binary && connectionString && nativeConnectionString && postgres, 'Use the native PostgreSQL qualification launcher');
  const directory = await mkdtemp(join(tmpdir(), 'gettok-service-restore-'));
  const providers = emulateProviderTransports();
  const bridge = await startBridge(binary);
  const { info } = bridge;
  let pool = new Pool({ connectionString, max: 6 });
  const prefix = `native_${randomUUID().replaceAll('-', '').slice(0,16)}`;
  // Source and packed consumers share the native owner in one qualification
  // run. A new SDK namespace cannot make the same merchant transaction payable
  // twice, so each scenario owns fresh provider identities. They stay fixed
  // across every retry, catalog restart and complete-owner restore below.
  const providerIdentity = `01${randomUUID().replaceAll('-', '').slice(0,24)}`;
  const providerRefs = { transaction: `txn_${providerIdentity}`, subscription: `sub_${providerIdentity}`,
    customer: `ctm_${providerIdentity}`, event: `evt_${providerIdentity}` };
  const workerErrors: string[] = [];
  const namespace = (): HostNamespace => ({ database: createNodePostgresPaymentDatabase(pool),
    paymentSchema: prefix + '_payments', jobSchema: prefix + '_jobs', scope: info.scope,
    producerNamespace: info.producerNamespace, consumerId, onError(error) { workerErrors.push(error.message); } });
  let host: Awaited<ReturnType<typeof startRuntime>> | undefined;
  const open = async (offers = [info.offer]) => startRuntime({ ...namespace(), offers, serviceSecret, callbackSecret,
    callbackUrl: info.url + '/internal/payments/evidence', paddle: { apiKey: 'synthetic-never-valid-key', apiVersion: 1,
      webhook: { endpointId: 'synthetic-native-endpoint', secret: webhookSecret, apiVersion: 1 } } });
  let providerMutations = 0;
  let intentId = '';
  providers.paddle.intercept({ path: /^\/transactions\??$/u, method: 'POST' }).reply((request) => {
    const command = JSON.parse(String(request.body)) as { custom_data: { payments: { intentId: string } } };
    intentId = command.custom_data.payments.intentId;
    providerMutations++;
    return { statusCode: 201, data: responseFixture(transactionFixture({ id: providerRefs.transaction, applicationId: info.scope.applicationId,
      intentId, status: 'ready', subscriptionRef: null, customerRef: null })) };
  });
  const nativeDump = join(directory, 'native-before-paid.dump');
  const producerDump = join(directory, 'producer-before-paid.dump');
  const horizon = new Date().toISOString();
  const beginRestore = (admin: Awaited<ReturnType<typeof openRecovery>>, sessionId: string, restoredConsumerIds: string[]) => admin.begin({
    sessionId, restoredConsumerIds, externalFence: { deploymentRef: 'installed-service-qualification',
      fenceRef: 'actual-host-stopped-native-ingress-fenced', appliedAt: new Date().toISOString() },
    restore: { horizon, uncertainFrom: horizon, uncertainThrough: new Date().toISOString(), reason: 'Complete disposable owner database restored from a logical archive' }, audit,
  });
  try {
    await execute(join(postgres, 'pg_dump'), ['--format=custom', '--no-owner', '--file', nativeDump, nativeConnectionString]);
    await migrateHost(namespace());
    host = await open();
    const checkout = await bridgeCall<{ kind: string; value: { intentId: string } }>(info, '/purchase', { hostUrl: `http://127.0.0.1:${host.port}` });
    assert.equal(checkout.kind, 'succeeded', JSON.stringify({ checkout, providerMutations }));
    assert.equal(checkout.value.intentId, intentId);
    const repeat = await bridgeCall<typeof checkout>(info, '/purchase', { hostUrl: `http://127.0.0.1:${host.port}` });
    assert.deepEqual(repeat, checkout);
    assert.equal(providerMutations, 1);
    assert.equal((await bridgeCall<NativeState>(info, '/state')).sdkIntentId, '');
    await host.close(); host = undefined;
    await bridgeCall(info, '/fence', {});
    await execute(join(postgres, 'pg_dump'), ['--format=custom', '--no-owner', '--file', producerDump, connectionString]);
    await bridgeCall(info, '/unfence', {});
    host = await open([{ ...info.offer, version: '2' }]);
    assert.deepEqual(await bridgeCall(info, '/purchase', { hostUrl: `http://127.0.0.1:${host.port}` }), checkout);
    assert.equal(providerMutations, 1, 'Catalog deployment cannot replace an existing purchase');
    const completion = eventFixture('transaction.completed', transactionFixture({ id: providerRefs.transaction,
      subscriptionRef: providerRefs.subscription, customerRef: providerRefs.customer,
      intentId, applicationId: info.scope.applicationId }), providerRefs.event);
    let providerReads = 0;
    providers.paddle.intercept({ path: /^\/events\?/u, method: 'GET' }).reply(() => {
      providerReads++;
      return { statusCode: 200, data: responseFixture([completion]) };
    }).persist();
    // Match the observed sandbox omission without inventing a false raw field.
    // Only the independently acquired, official-SDK-mapped API event can qualify
    // the payment; this scenario never calls an operator refresh or scan method.
    const rawCompletion = structuredClone(completion);
    const completedData = rawCompletion['data'] as Record<string, unknown>;
    const details = completedData['details'] as Record<string, unknown>;
    const rawLines = details['line_items'] as Record<string, unknown>[];
    for (const line of rawLines) delete line['proration'];
    const event = JSON.stringify(rawCompletion);
    const ts = Math.floor(Date.now()/1000);
    const signature = `ts=${ts};h1=${createHmac('sha256',webhookSecret).update(`${ts}:${event}`).digest('hex')}`;
    const accepted = await fetch(`http://127.0.0.1:${host.port}/webhooks/paddle`, { method: 'POST', headers: { 'content-type': 'application/json', 'paddle-signature': signature }, body: event });
    assert.equal(accepted.status, 200, await accepted.text());
    // The pinned SDK's default failure cooldown is 30 seconds. Its pg-boss
    // repair runs once per minute, with a 30-second scheduler monitor and a
    // 5-second cron-worker poll. Observe that full path without changing the
    // runtime schedule, forcing a repair or weakening the same-effect assertion.
    const paid = await waitState(info, (state) => state.grants === 1 && state.appliedDeliveries >= 2, 150_000);
    t.diagnostic(`NOWPayments native paid state: ${JSON.stringify({
      orders: paid.orders,
      receipts: paid.receipts,
      deliveries: paid.deliveries,
      appliedDeliveries: paid.appliedDeliveries,
      cycles: paid.cycles.length,
      sdkIntentId: paid.sdkIntentId,
      lostAck: paid.lostAck,
    })}`);
    assert.equal(paid.orders, 1);
    assert.equal(paid.sdkIntentId, intentId);
    assert.equal(paid.lostAck, true);
    assert.equal(paid.cycles[0]?.startsAt, fixturePeriod.starts_at);
    assert.equal(paid.cycles[0]?.endsAt, fixturePeriod.ends_at);
    assert.equal(providerMutations, 1);
    assert.ok(providerReads > 0, 'Incomplete raw completion requires automatic authenticated API acquisition');
    assert.equal(paid.heldGrants, 0);
    const readStore = await createPostgresPaymentStore({
      database: createNodePostgresPaymentDatabase(pool), schema: prefix + '_payments', scope: info.scope,
    });
    // Signed simulator data may refer to this real paid fixture. Preserve its
    // diagnostic custody without issuing financial scans, granting a new cycle,
    // or putting an adverse barrier on the existing usable allowance.
    for (const [index, simulated] of [
      completion,
      eventFixture('adjustment.updated', adjustmentFixture({ transactionRef: providerRefs.transaction, status: 'approved' })),
    ].entries()) {
      const simulatedId = `ntfsimevt_${providerIdentity.slice(0, 25)}${index}`;
      const body = JSON.stringify({ ...simulated, event_id: simulatedId });
      const now = Math.floor(Date.now() / 1000);
      const signed = `ts=${now};h1=${createHmac('sha256', webhookSecret).update(`${now}:${body}`).digest('hex')}`;
      const result: Response = await fetch(`http://127.0.0.1:${host.port}/webhooks/paddle`, {
        method: 'POST', headers: { 'content-type': 'application/json', 'paddle-signature': signed }, body,
      });
      assert.equal(result.status, 200, await result.clone().text());
      const admitted = await result.json() as { value: { inputId: string } };
      // The webhook ACK precedes asynchronous inbox processing, so a bounded
      // 15-second wait samples durable status every 50 milliseconds before assertions.
      const deadline = Date.now() + 15_000;
      let loaded = await readStore.loadReductionInput(info.scope, admitted.value.inputId);
      while (loaded?.state.inbox[admitted.value.inputId]?.state === 'pending' && Date.now() < deadline) {
        await setTimeout(50);
        loaded = await readStore.loadReductionInput(info.scope, admitted.value.inputId);
      }
      const record = loaded?.state.inbox[admitted.value.inputId];
      assert.ok(record);
      assert.equal(record.state, 'processed');
      assert.equal(record.input.observation.kind, 'unsupported');
      assert.deepEqual(inputRoutes(record.input), []);
      assert.equal(await readStore.readCheckpoint(info.scope, `webhook-reconcile-${simulatedId}`), undefined);
      const unchanged = await bridgeCall<NativeState>(info, '/state');
      assert.equal(unchanged.grants, paid.grants);
      assert.equal(unchanged.heldGrants, 0);
      assert.deepEqual(unchanged.cycles, paid.cycles);
      assert.equal(providerMutations, 1);
    }
    const originalCheckpoints = await nativeCheckpoints(info);
    assert.ok(originalCheckpoints.length > 0);
    await host.close(); host = undefined;
    await bridgeCall(info, '/fence', {});

    // Complete native owner restore removes neither selected rows nor deduplication
    // selectively: the entire pre-payment database archive is reinstated under the fence.
    await execute(join(postgres, 'pg_restore'), ['--clean', '--if-exists', '--no-owner', '--exit-on-error', '--dbname', nativeConnectionString, nativeDump]);
    assert.equal((await bridgeCall<NativeState>(info, '/state')).grants, 0);
    let admin = await openRecovery(namespace());
    let recovery = await beginRestore(admin, 'native-owner-restored', [consumerId]);
    recovery = await requiredRecoveryScans(admin, recovery);
    recovery = await registerNativeManifest(admin, recovery, await nativeCheckpoints(info));
    await assert.rejects(admin.resume(recovery.sessionId, recovery.revision, audit), PaymentRecoveryBlockedError);
    for (let page = 0; recovery.backfills[consumerId]?.status === 'pending' && page < 10; page++) recovery = await admin.backfillRestoredConsumer(recovery.sessionId, recovery.revision, consumerId, 100, audit);
    recovery = await admin.resume(recovery.sessionId, recovery.revision, audit);
    assert.equal(recovery.status, 'resumed');
    await bridgeCall(info, '/unfence', {});
    host = await open();
    const restored = await waitState(info, (state) => state.grants === 1 && state.receipts === paid.receipts);
    assert.deepEqual(restored.cycles, paid.cycles);
    assert.equal(restored.orders, 1);
    assert.deepEqual(await nativeCheckpoints(info), originalCheckpoints);
    assert.equal(providerMutations, 1);
    await host.close(); host = undefined;
    await bridgeCall(info, '/fence', {});

    // Restore the entire older producer owner while native effects survive.
    // Public comparison must block missing original history before normal jobs restart.
    await pool.end();
    pool = new Pool({ connectionString, max: 6 });
    const producerDatabase = new URL(connectionString);
    const databaseName = decodeURIComponent(producerDatabase.pathname.slice(1));
    assert.equal(producerDatabase.hostname, '127.0.0.1');
    assert.ok(databaseName.endsWith('_test'));
    const connection = ['--host', producerDatabase.hostname, '--port', producerDatabase.port,
      '--username', decodeURIComponent(producerDatabase.username)];
    // Restore the complete disposable database into an empty owner unit. This
    // also handles pg-boss inherited partition constraints without selective row edits.
    await execute(join(postgres, 'dropdb'), [...connection, '--force', databaseName]);
    await execute(join(postgres, 'createdb'), [...connection, databaseName]);
    await execute(join(postgres, 'pg_restore'), ['--no-owner', '--exit-on-error', '--dbname', connectionString, producerDump]);
    admin = await openRecovery(namespace());
    recovery = await beginRestore(admin, 'producer-owner-restored', []);
    recovery = await requiredRecoveryScans(admin, recovery);
    recovery = await registerNativeManifest(admin, recovery, await nativeCheckpoints(info));
    assert.equal(recovery.consumers[consumerId]?.status, 'blocked');
    await assert.rejects(admin.resume(recovery.sessionId, recovery.revision, audit), PaymentRecoveryBlockedError);
    assert.equal((await admin.read(recovery.sessionId))?.status, 'fenced');
    assert.equal((await bridgeCall<NativeState>(info, '/state')).grants, 1);
    assert.equal(providerMutations, 1);
    t.diagnostic('SYNTHETIC: actual SDK HTTP/PG jobs → native Go SQL; original payment idempotency, commit-before-lost-ACK, full consumer dump replay, full producer dump blocked. No live Paddle/PITR/HA qualification.');
  } catch (error) {
    t.diagnostic(`SDK worker observations: ${JSON.stringify(workerErrors)}`);
    throw error;
  } finally {
    // Join accepted SDK work before closing its pool, then stop the native receiver
    // and transport fixture before deleting only this run's complete owner archives.
    try { if (host !== undefined) await host.close(); }
    finally {
      await pool.end();
      await bridge.close();
      await providers.close();
      await rm(directory, { recursive: true, force: true });
    }
  }
});


/** The installed NOWPayments profile preserves one fixed quote through authenticated read and native SQL.
 * An intercepted sandbox also exercises a lost evidence ACK without allowing another provider mutation.
 */
/** startNowPaymentsOwner composes the installed SDK host, an emulated NOWPayments API and the real Go owner
 * for one fixed-quote purchase. The emulated provider issues one fixed-rate payment and answers every
 * authenticated read of it with read(payment). Close stops the host, the pool, the bridge and the emulation in order.
 */
async function startNowPaymentsOwner(read: (payment: { transactionRef: string; intentId: string }) => Record<string, unknown>) {
  const binary = process.env['GETTOK_NATIVE_SERVICE_BINARY'];
  const connectionString = process.env['GETTOK_PAYMENTS_TEST_DATABASE_URL'];
  assert.ok(binary && connectionString, 'Use the native PostgreSQL qualification launcher');
  const providers = emulateProviderTransports();
  const bridge = await startBridge(binary, 'one_time');
  const { info } = bridge;
  const pool = new Pool({ connectionString, max: 8 });
  const database = createNodePostgresPaymentDatabase(pool);
  const prefix = `native_np_${randomUUID().replaceAll('-', '').slice(0, 16)}`;
  const workerErrors: string[] = [];
  const onError = (error: Error) => { workerErrors.push(error.cause instanceof Error ? `${error.message}: ${error.cause.message}` : error.message); };
  const primaryScope: PaymentScope = {
    ...info.scope,
    provider: 'paddle',
    paymentAccountId: 'unused-paddle-manual-fixture',
  };
  const primaryNamespace: HostNamespace = {
    database,
    paymentSchema: prefix + '_primary_payments',
    jobSchema: prefix + '_primary_jobs',
    scope: primaryScope,
    producerNamespace: info.producerNamespace + '-paddle',
    consumerId: consumerId + '-paddle',
    onError,
  };
  const manualNamespace: HostNamespace = {
    database,
    paymentSchema: prefix + '_manual_payments',
    jobSchema: prefix + '_manual_jobs',
    scope: info.scope,
    producerNamespace: info.producerNamespace,
    consumerId,
    onError,
  };
  const { fixedQuote, ...paddleOffer } = info.offer;
  assert.ok(fixedQuote, 'The one-time bridge fixture must retain its fixed USD quote');
  const primaryOffer: OfferSnapshot = {
    ...paddleOffer,
    offerId: 'unused-paddle-monthly',
    profile: 'monthly',
    lines: [{ providerPriceRef: 'price_unused', benefitSlotId: 'native_allowance', quantity: 1 }],
  };
  const provider = createNowPaymentsProvider({
    scope: info.scope,
    transport: fetch,
    apiKey: 'synthetic-nowpayments-api-key',
    webhook: { endpointId: 'synthetic-nowpayments-endpoint', secret: manualWebhookSecret },
  });
  let host: Awaited<ReturnType<typeof startRuntime>> | undefined;
  const owner = {
    info,
    provider,
    workerErrors,
    transactionRef: 'pay_' + randomUUID().replaceAll('-', '').slice(0, 24),
    transferAddress: 'syntheticTRONaddress123456789',
    intentId: '',
    providerMutations: 0,
    providerReads: 0,
    hostUrl: '',
    async close() {
      try { if (host !== undefined) await host.close(); }
      finally {
        try { await pool.end(); }
        finally {
          try { await bridge.close(); }
          finally { await providers.close(); }
        }
      }
    },
  };

  providers.nowpayments.intercept({ path: '/v1/payment', method: 'POST' }).reply((request) => {
    const command = JSON.parse(String(request.body)) as Record<string, unknown>;
    assert.equal(command['price_amount'], '10.00');
    assert.equal(command['price_currency'], 'usd');
    assert.equal(command['pay_currency'], 'usdttrc20');
    assert.equal(command['is_fixed_rate'], true);
    assert.equal(command['is_fee_paid_by_user'], true);
    owner.intentId = String(command['order_id']);
    owner.providerMutations++;
    return {
      statusCode: 201,
      data: {
        payment_id: owner.transactionRef,
        order_id: owner.intentId,
        pay_address: owner.transferAddress,
        pay_amount: 0.25,
        price_amount: 10,
        price_currency: 'usd',
        pay_currency: 'usdttrc20',
        network: 'trx',
        payment_status: 'waiting',
        updated_at: new Date().toISOString(),
      },
    };
  });
  providers.nowpayments.intercept({ path: `/v1/payment/${owner.transactionRef}`, method: 'GET' }).reply(() => {
    owner.providerReads++;
    return { statusCode: 200, data: read(owner) };
  }).persist();

  try {
    await migrateHost(primaryNamespace);
    await migrateHost(manualNamespace);
    host = await startRuntime({
      ...primaryNamespace,
      offers: [primaryOffer],
      serviceSecret,
      callbackSecret,
      callbackUrl: info.url + '/internal/payments/evidence',
      paddle: {
        apiKey: 'synthetic-unused-paddle-key',
        apiVersion: 1,
        webhook: { endpointId: 'synthetic-unused-paddle-endpoint', secret: webhookSecret, apiVersion: 1 },
      },
      manual: {
        ...manualNamespace,
        offers: [info.offer],
        serviceSecret: manualServiceSecret,
        callbackSecret: manualCallbackSecret,
        callbackUrl: info.url + '/internal/payments/evidence/nowpayments',
        provider,
      },
    });
  } catch (error) {
    await owner.close();
    throw error;
  }
  owner.hostUrl = `http://127.0.0.1:${host.port}`;
  return owner;
}

/** nowPaymentsPayment builds one emulated NOWPayments payment body for the owner's fixed-rate payment. */
function nowPaymentsPayment(owner: { transactionRef: string; intentId: string }, changes: Record<string, unknown>): Record<string, unknown> {
  return {
    payment_id: owner.transactionRef,
    order_id: owner.intentId,
    payment_status: 'finished',
    price_amount: 10,
    price_currency: 'usd',
    pay_currency: 'usdttrc20',
    network: 'trx',
    pay_amount: 0.25,
    actually_paid: 0.25,
    actually_paid_at_fiat: 10,
    fee: { currency: 'trx', depositFee: 0.001, withdrawalFee: 0, serviceFee: 0.002 },
    updated_at: new Date().toISOString(),
    ...changes,
  };
}

/** signNowPaymentsIpn signs a callback the way NOWPayments does, over recursively sorted keys. */
function signNowPaymentsIpn(callback: Record<string, unknown>): { body: string; signature: string } {
  const canonical = JSON.stringify(sortIpnValue(callback));
  assert.ok(canonical !== undefined);
  return { body: JSON.stringify(callback), signature: createHmac('sha512', manualWebhookSecret).update(canonical).digest('hex') };
}

/** postNowPaymentsIpn delivers one signed callback to the host and requires its acknowledgment. */
async function postNowPaymentsIpn(hostUrl: string, callback: Record<string, unknown>) {
  const { body, signature } = signNowPaymentsIpn(callback);
  const response = await fetch(`${hostUrl}/webhooks/nowpayments`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'x-nowpayments-sig': signature },
    body,
  });
  assert.equal(response.status, 200, await response.text());
}

/** startNowPaymentsCheckout starts the owner's purchase through the Go facade and retains the checkout as production does. */
async function startNowPaymentsCheckout(owner: Awaited<ReturnType<typeof startNowPaymentsOwner>>) {
  const checkout = await bridgeCall<{ kind: string; value?: { intentId: string; transactionRef?: string } }>(
    owner.info, '/purchase', { hostUrl: owner.hostUrl, save: true },
  );
  assert.equal(checkout.kind, 'succeeded', JSON.stringify(checkout));
  assert.equal(checkout.value?.transactionRef, owner.transactionRef, 'The checkout must name the provider payment it created');
  const state = await bridgeCall<NativeState>(owner.info, '/state');
  assert.equal(state.state, 'pending');
  assert.equal(state.sdkIntentId, owner.intentId);
}

await test('NOWPayments fixed quote reaches one native paid cycle through the installed SDK and Go owner', {
  skip: process.env['GETTOK_NATIVE_SERVICE_BINARY'] === undefined,
  timeout: 300_000,
}, async (t) => {
  const owner = await startNowPaymentsOwner((payment) => nowPaymentsPayment(payment, {}));
  const { info } = owner;
  try {
    const checkout = await bridgeCall<{
      kind: string;
      value?: { intentId: string; checkout: { transfer?: { address: string; asset: string; amount: string } } };
    }>(info, '/purchase', { hostUrl: owner.hostUrl });
    assert.equal(checkout.kind, 'succeeded', JSON.stringify(checkout));
    assert.ok(checkout.value);
    assert.equal(checkout.value.intentId, owner.intentId);
    assert.deepEqual(checkout.value.checkout.transfer, {
      address: owner.transferAddress,
      asset: 'usdttrc20',
      amount: '0.25',
    });

    const repeated = await bridgeCall<typeof checkout>(info, '/purchase', { hostUrl: owner.hostUrl });
    assert.deepEqual(repeated, checkout);
    assert.equal(owner.providerMutations, 1, 'Repeated native request must reuse the original NOWPayments intent');
    assert.equal((await bridgeCall<NativeState>(info, '/state')).sdkIntentId, '');

    const callback = nowPaymentsPayment(owner, {});
    const callbackBody = JSON.stringify(callback);
    // The provider recursively sorts nested object keys after Node JSON.parse; this fixture includes its documented fee object.
    const invalid = await fetch(`${owner.hostUrl}/webhooks/nowpayments`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-nowpayments-sig': '0'.repeat(128) },
      body: callbackBody,
    });
    assert.equal(invalid.status, 401, await invalid.text());
    assert.equal(owner.providerReads, 0, 'An invalid IPN signature must be rejected before an authenticated API read');
    const unpaid = await bridgeCall<NativeState>(info, '/state');
    assert.equal(unpaid.grants, 0);
    assert.equal(unpaid.receipts, 0);
    assert.equal(unpaid.deliveries, 0);

    const { signature } = signNowPaymentsIpn(callback);
    assert.equal(
      verifySandboxIpn(Buffer.from(callbackBody), signature, manualWebhookSecret).signatureMatched,
      true,
      'The independently signed nested callback must match the SDK IPN verifier',
    );
    assert.equal(
      owner.provider.verifyWebhook(Buffer.from(callbackBody), signature).kind,
      'succeeded',
      'The SDK provider must admit the signed callback before HTTP routing',
    );
    await postNowPaymentsIpn(owner.hostUrl, callback);

    const paid = await waitState(info, (state) => state.grants === 1 && state.appliedDeliveries >= 2, 150_000);
    assert.equal(paid.orders, 1);
    assert.equal(paid.receipts, 2, 'The signed webhook observation and authenticated API read retain separate receipts');
    assert.equal(paid.deliveries, 3);
    assert.equal(paid.appliedDeliveries, 2);
    assert.equal(paid.sdkIntentId, owner.intentId);
    assert.equal(paid.bindingId, '');
    assert.equal(paid.cycles.length, 1);
    const cycle = paid.cycles[0];
    assert.ok(cycle);
    const startsAt = new Date(cycle.startsAt);
    const endsAt = new Date(cycle.endsAt);
    assert.ok(Number.isFinite(startsAt.getTime()) && Number.isFinite(endsAt.getTime()));
    const lastDayOfNextMonth = new Date(Date.UTC(startsAt.getUTCFullYear(), startsAt.getUTCMonth() + 2, 0)).getUTCDate();
    const expectedEnd = new Date(startsAt);
    expectedEnd.setUTCDate(Math.min(startsAt.getUTCDate(), lastDayOfNextMonth));
    expectedEnd.setUTCMonth(startsAt.getUTCMonth() + 1);
    assert.equal(endsAt.getTime(), expectedEnd.getTime(), 'The first retained manual receipt anchors one UTC calendar month');
    assert.equal(paid.lostAck, true);
    assert.equal(owner.providerMutations, 1);
    assert.ok(owner.providerReads >= 1, 'Signed notification must be followed by an independent authenticated payment read');
    // The signed webhook and authenticated API read retain two revisions.
    // The lost ACK retries the authenticated-read delivery once.
    // Only the authenticated revision may create the single paid cycle asserted above.
    const checkpoints = await nativeCheckpoints(info);
    assert.equal(checkpoints.length, 2);
    assert.ok(checkpoints.every((checkpoint) =>
      checkpoint.aggregate.type === 'transaction' && checkpoint.aggregate.id === owner.transactionRef,
    ));
    // Export pages use opaque message IDs, so their order does not imply aggregate revision order.
    assert.deepEqual(
      checkpoints.map((checkpoint) => checkpoint.revision).toSorted((left, right) => left - right),
      [1, 2],
    );
    assert.ok(checkpoints.every((checkpoint) => /^[a-f0-9]{64}$/u.test(checkpoint.bodyDigest)));
    t.diagnostic('SYNTHETIC: NOWPayments fixed USD quote → signed IPN → authenticated API read → SDK PostgreSQL custody → Go native receipt and one paid cycle; lost ACK replayed without another provider mutation. No live sandbox or production qualification.');
  } catch (error) {
    t.diagnostic(`NOWPayments worker observations: ${JSON.stringify(owner.workerErrors)}`);
    throw error;
  } finally {
    await owner.close();
  }
});

// Adverse evidence without a completion reaches the Go owner with no purchase key, exactly as the
// SDK publishes it. These runs prove the checkout's provider transaction is what finds the purchase.
await test('NOWPayments expired unpaid payment releases the one-time purchase and a late deposit stays held', {
  skip: process.env['GETTOK_NATIVE_SERVICE_BINARY'] === undefined,
  timeout: 300_000,
}, async (t) => {
  let observed: Record<string, unknown> = {};
  const owner = await startNowPaymentsOwner(() => observed);
  const { info } = owner;
  try {
    await startNowPaymentsCheckout(owner);
    observed = nowPaymentsPayment(owner, { payment_status: 'expired', actually_paid: 0, actually_paid_at_fiat: 0 });
    await postNowPaymentsIpn(owner.hostUrl, observed);
    const expired = await waitState(info, (state) => state.state === 'expired', 150_000);
    assert.equal(expired.grants, 0);
    assert.equal(expired.cycles.length, 0);
    await waitExports(info, (receipts) => receipts.length > 0 &&
      receipts.every((receipt) => receipt.purchaseKey === '' && receipt.disposition === 'held') &&
      receipts.some((receipt) => receipt.reason === 'adverse_unfunded'));

    // A deposit after expiry is funded adverse evidence for a released purchase: held, never granted.
    observed = nowPaymentsPayment(owner, { payment_status: 'partially_paid', actually_paid: 0.1, actually_paid_at_fiat: 4 });
    await postNowPaymentsIpn(owner.hostUrl, observed);
    await waitExports(info, (receipts) => receipts.some((receipt) => receipt.reason === 'adverse_evidence'));
    const late = await bridgeCall<NativeState>(info, '/state');
    assert.equal(late.state, 'expired');
    assert.equal(late.grants, 0);
    assert.equal(late.cycles.length, 0);
    assert.ok((await bridgeCall<NativeExport[]>(info, '/exports')).every((receipt) => receipt.disposition === 'held'));
    t.diagnostic('SYNTHETIC: NOWPayments expired payment with nothing received → keyless SDK evidence → purchase expired; late deposit held without a grant.');
  } catch (error) {
    t.diagnostic(`NOWPayments worker observations: ${JSON.stringify(owner.workerErrors)}`);
    throw error;
  } finally {
    await owner.close();
  }
});

// The SDK marks an expiry unfunded only while nothing names an incoming transaction. A read that
// reports expired with zero actually_paid but names a payin_hash saw a deposit the provider has not
// credited, so the purchase must stay held for an operator instead of being released for a new quote.
// The run follows the sandbox evidence: a waiting IPN wakes the authenticated read, and the read
// carries the expiry, because the IPN itself never carries payin_hash.
await test('NOWPayments expiry whose read names an incoming transaction holds the one-time purchase', {
  skip: process.env['GETTOK_NATIVE_SERVICE_BINARY'] === undefined,
  timeout: 300_000,
}, async (t) => {
  let observed: Record<string, unknown> = {};
  const owner = await startNowPaymentsOwner(() => observed);
  const { info } = owner;
  try {
    await startNowPaymentsCheckout(owner);
    observed = nowPaymentsPayment(owner, {
      payment_status: 'expired',
      actually_paid: 0,
      actually_paid_at_fiat: 0,
      payin_hash: 'a3669d3eae212432dbd08ce34e3d2b5ae6ee80e7a4d04a0650b2d15784430dd5',
    });
    await postNowPaymentsIpn(owner.hostUrl, nowPaymentsPayment(owner, { payment_status: 'waiting', actually_paid: 0, actually_paid_at_fiat: 0 }));
    const held = await waitState(info, (state) => state.state === 'held', 150_000);
    assert.equal(held.grants, 0);
    assert.equal(held.cycles.length, 0);
    assert.ok(owner.providerReads >= 1, 'The expiry must come from the authenticated payment read');
    await waitExports(info, (receipts) => receipts.some((receipt) => receipt.reason === 'adverse_evidence'));
    const receipts = await bridgeCall<NativeExport[]>(info, '/exports');
    assert.ok(
      receipts.every((receipt) => receipt.purchaseKey === '' && receipt.disposition === 'held' && receipt.reason !== 'adverse_unfunded'),
      JSON.stringify(receipts.map((receipt) => receipt.reason)),
    );
    assert.equal((await bridgeCall<NativeState>(info, '/state')).state, 'held', 'No later evidence may release the purchase');
    t.diagnostic('SYNTHETIC: NOWPayments waiting IPN → authenticated read reports expired, zero paid, payin_hash → keyless adverse evidence without the unfunded mark → purchase held, no grant.');
  } catch (error) {
    t.diagnostic(`NOWPayments worker observations: ${JSON.stringify(owner.workerErrors)}`);
    throw error;
  } finally {
    await owner.close();
  }
});

await test('NOWPayments short payment holds the one-time purchase for an operator', {
  skip: process.env['GETTOK_NATIVE_SERVICE_BINARY'] === undefined,
  timeout: 300_000,
}, async (t) => {
  let observed: Record<string, unknown> = {};
  const owner = await startNowPaymentsOwner(() => observed);
  const { info } = owner;
  try {
    await startNowPaymentsCheckout(owner);
    observed = nowPaymentsPayment(owner, { payment_status: 'partially_paid', actually_paid: 0.1, actually_paid_at_fiat: 4 });
    await postNowPaymentsIpn(owner.hostUrl, observed);
    const held = await waitState(info, (state) => state.state === 'held', 150_000);
    assert.equal(held.grants, 0);
    assert.equal(held.cycles.length, 0);
    await waitExports(info, (receipts) => receipts.length > 0 &&
      receipts.every((receipt) => receipt.purchaseKey === '' && receipt.disposition === 'held') &&
      receipts.some((receipt) => receipt.reason === 'adverse_evidence'));
    t.diagnostic('SYNTHETIC: NOWPayments short payment → keyless SDK evidence → purchase held for an operator, no grant.');
  } catch (error) {
    t.diagnostic(`NOWPayments worker observations: ${JSON.stringify(owner.workerErrors)}`);
    throw error;
  } finally {
    await owner.close();
  }
});


/** liveSandbox reads the opt-in real NOWPayments sandbox inputs; secrets come only from the environment. */
function liveSandbox() {
  const apiKey = process.env['NOWPAYMENTS_SANDBOX_API_KEY'];
  const ipnSecret = process.env['NOWPAYMENTS_SANDBOX_IPN_SECRET'];
  const ipnCallbackUrl = process.env['GETTOK_NOWPAYMENTS_IPN_PUBLIC_URL'];
  const relay = process.env['GETTOK_NOWPAYMENTS_IPN_RELAY_DIR'];
  if (process.env['GETTOK_NOWPAYMENTS_SANDBOX_LIVE'] !== 'true' || !apiKey || !ipnSecret || !ipnCallbackUrl || !relay) return undefined;
  return { apiKey, ipnSecret, ipnCallbackUrl, relay };
}

/** runLiveSandbox drives one real sandbox payment from the Go facade to a native paid cycle.
 * The public HTTPS relay forwards genuine signed IPN bytes to this host, or drops all of them
 * when loseNotifications is set, so the buyer-scoped refresh route must recover the payment.
 */
async function runLiveSandbox(t: { diagnostic: (message: string) => void }, loseNotifications: boolean) {
  const live = liveSandbox();
  const binary = process.env['GETTOK_NATIVE_SERVICE_BINARY'];
  const connectionString = process.env['GETTOK_PAYMENTS_TEST_DATABASE_URL'];
  assert.ok(live && binary && connectionString, 'Live sandbox qualification needs its launcher inputs');
  const bridge = await startBridge(binary, 'one_time', true);
  const { info } = bridge;
  const pool = new Pool({ connectionString, max: 8 });
  const database = createNodePostgresPaymentDatabase(pool);
  const prefix = `native_live_${randomUUID().replaceAll('-', '').slice(0, 12)}`;
  const workerErrors: string[] = [];
  const onError = (error: Error) => { workerErrors.push(error.cause instanceof Error ? `${error.message}: ${error.cause.message}` : error.message); };
  const primaryNamespace: HostNamespace = { database, paymentSchema: prefix + '_primary_payments', jobSchema: prefix + '_primary_jobs',
    scope: { ...info.scope, provider: 'paddle', paymentAccountId: 'unused-paddle-manual-fixture' },
    producerNamespace: info.producerNamespace + '-paddle', consumerId: consumerId + '-paddle', onError };
  const manualNamespace: HostNamespace = { database, paymentSchema: prefix + '_manual_payments', jobSchema: prefix + '_manual_jobs',
    scope: info.scope, producerNamespace: info.producerNamespace, consumerId, onError };
  const { fixedQuote, ...paddleOffer } = info.offer;
  assert.ok(fixedQuote);
  const provider = createNowPaymentsSandboxProvider({
    scope: info.scope, apiKey: live.apiKey, ipnCallbackUrl: live.ipnCallbackUrl, feePaidByUser: true, simulatedSandboxCollection: true,
    webhook: { endpointId: 'gettok-a0-live-ipn', secret: live.ipnSecret },
  });
  let host: Awaited<ReturnType<typeof startRuntime>> | undefined;
  try {
    await migrateHost(primaryNamespace);
    await migrateHost(manualNamespace);
    host = await startRuntime({
      ...primaryNamespace,
      offers: [{ ...paddleOffer, offerId: 'unused-paddle-monthly', profile: 'monthly', lines: [{ providerPriceRef: 'price_unused', benefitSlotId: 'native_allowance', quantity: 1 }] }],
      serviceSecret, callbackSecret, callbackUrl: info.url + '/internal/payments/evidence',
      paddle: { apiKey: 'synthetic-unused-paddle-key', apiVersion: 1, webhook: { endpointId: 'synthetic-unused-paddle-endpoint', secret: webhookSecret, apiVersion: 1 } },
      manual: { ...manualNamespace, offers: [info.offer], serviceSecret: manualServiceSecret, callbackSecret: manualCallbackSecret,
        callbackUrl: info.url + '/internal/payments/evidence/nowpayments', provider },
    });
    const hostUrl = `http://127.0.0.1:${host.port}`;
    await writeFile(join(live.relay, 'upstream.txt'), hostUrl);
    const checkout = await bridgeCall<{ kind: string; value?: { intentId: string; transactionRef: string; checkout: { transfer?: { address: string; asset: string; amount: string } } } }>(
      info, '/purchase', { hostUrl });
    assert.equal(checkout.kind, 'succeeded', JSON.stringify(checkout.kind));
    assert.ok(checkout.value?.checkout.transfer);
    const { intentId, transactionRef } = checkout.value;
    assert.equal(checkout.value.checkout.transfer.asset, 'usdttrc20');
    assert.match(checkout.value.checkout.transfer.address, /^T[1-9A-HJ-NP-Za-km-z]{33}$/u);
    await writeFile(join(live.relay, 'plan.json'), JSON.stringify(loseNotifications ? { [transactionRef]: 99 } : {}));
    t.diagnostic(`LIVE sandbox payment ${transactionRef} for intent ${intentId}, ${checkout.value.checkout.transfer.amount} USDT TRC20, notifications ${loseNotifications ? 'dropped' : 'relayed'}`);
    let paid: NativeState;
    if (loseNotifications) {
      // Wait until the sandbox finishes the payment; every IPN delivery is answered 500 by the relay.
      const deadline = Date.now() + 240_000;
      for (;;) {
        const read = await provider.readTransactionInput!(transactionRef);
        if (read.kind === 'succeeded' && read.value.observation.kind === 'transaction' && read.value.observation.status === 'finished') break;
        assert.ok(Date.now() < deadline, 'Sandbox payment did not finish');
        await setTimeout(10_000);
      }
      const before = await bridgeCall<NativeState>(info, '/state');
      assert.equal(before.grants, 0, 'Dropped notifications must not grant');
      const refresh = await fetch(hostUrl + '/v1/purchases/refresh', { method: 'POST', body: JSON.stringify({ buyerId: info.buyerId, intentId }),
        headers: { authorization: `Bearer ${manualServiceSecret}`, 'content-type': 'application/json', 'x-payments-contract': '1',
          'x-payments-application': info.scope.applicationId, 'x-payments-account': info.scope.paymentAccountId, 'x-payments-environment': info.scope.environment } });
      const refreshed = await refresh.json() as { kind: string; value?: number };
      assert.equal(refreshed.kind, 'succeeded', JSON.stringify(refreshed));
      paid = await waitState(info, (state) => state.grants === 1, 120_000);
    } else {
      paid = await waitState(info, (state) => state.grants === 1, 300_000);
    }
    assert.equal(paid.orders, 1);
    assert.equal(paid.cycles.length, 1);
    assert.equal(paid.sdkIntentId, intentId);
    assert.equal(paid.heldGrants, 0);
    t.diagnostic(`LIVE grant: state=${paid.state} receipts=${paid.receipts} deliveries=${paid.deliveries} cycle=${JSON.stringify(paid.cycles[0])}`);
  } catch (error) {
    t.diagnostic(`Live worker observations: ${JSON.stringify(workerErrors)}`);
    throw error;
  } finally {
    await writeFile(join(live.relay, 'upstream.txt'), '');
    try { if (host !== undefined) await host.close(); }
    finally {
      try { await pool.end(); }
      finally { await bridge.close(); }
    }
  }
}

/** Real NOWPayments sandbox: a genuine signed IPN relayed through public HTTPS reaches one native paid cycle. */
await test('LIVE NOWPayments sandbox payment reaches one native paid cycle through a genuine IPN', {
  skip: liveSandbox() === undefined || process.env['GETTOK_NATIVE_SERVICE_BINARY'] === undefined,
  timeout: 420_000,
}, async (t) => runLiveSandbox(t, false));

/** Real NOWPayments sandbox: with every IPN lost, the buyer-scoped refresh recovers the same single paid cycle. */
await test('LIVE NOWPayments sandbox payment is recovered by refresh after every IPN is lost', {
  skip: liveSandbox() === undefined || process.env['GETTOK_NATIVE_SERVICE_BINARY'] === undefined,
  timeout: 420_000,
}, async (t) => runLiveSandbox(t, true));

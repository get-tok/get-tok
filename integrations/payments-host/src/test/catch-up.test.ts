import assert from 'node:assert/strict';
import { test } from 'node:test';
import { createPaymentReconciler } from '@agent-teams/payments-core';
import type { PaymentScope, ReconciliationQuery, ScanCheckpoint } from '@agent-teams/payments-core';
import { MemoryPaymentStore } from '@agent-teams/payments-core/testing';
import { catchUpEpoch, catchUpEventTypes, catchUpScanId, createCatchUp, validateCatchUpConfig } from '../catch-up.js';
import type { CatchUpScans } from '../catch-up.js';

// catch-up.test.ts checks the risky parts of periodic scans without a provider:
// window chaining from the persisted previous end (including after a restart),
// one scan per event type, bounded backoff for gap checkpoints and a stop that
// cannot hang on a stuck admission.

const config = validateCatchUpConfig({ intervalSeconds: 300, windowSeconds: 600 });
const minute = 60_000;

/** fakeScans keeps SDK checkpoints in memory like the durable scan owner. */
function fakeScans(stuck = false) {
  const saved = new Map<string, ScanCheckpoint>();
  const begun: { scanId: string; epoch: string; query: ReconciliationQuery }[] = [];
  const retried: string[] = [];
  const scans: CatchUpScans = {
    async begin(scanId, epoch, query) {
      begun.push({ scanId, epoch, query });
      if (stuck) await new Promise(() => undefined);
      if (!saved.has(scanId)) saved.set(scanId, { scanId, epoch, query, queryFingerprint: 'fixture', status: 'running' });
      return { kind: 'saved' };
    },
    async read(scanId) {
      return saved.get(scanId);
    },
    async retry(checkpoint) {
      retried.push(checkpoint.scanId);
      saved.set(checkpoint.scanId, { ...checkpoint, status: 'running' });
      return { kind: 'saved' };
    },
  };
  return { saved, begun, retried, scans };
}

function window(query: ReconciliationQuery | undefined): { from: string; to: string; eventType: string | undefined } {
  assert.equal(query?.kind, 'events');
  if (query?.kind !== 'events') throw new Error('unreachable');
  return { from: query.from, to: query.to, eventType: query.eventType };
}

await test('configuration needs two to four intervals per window and a bounded lookback', () => {
  assert.deepEqual(validateCatchUpConfig({ intervalSeconds: 300, windowSeconds: 1200, maxLookbackSeconds: 86_400 }),
    { intervalSeconds: 300, windowSeconds: 1200, maxLookbackSeconds: 86_400 });
  for (const bad of [null, [], { intervalSeconds: 300, windowSeconds: 599 }, { intervalSeconds: 300, windowSeconds: 1201 },
    { intervalSeconds: 10, windowSeconds: 30 }, { intervalSeconds: 300, windowSeconds: 600, maxLookbackSeconds: 300 },
    { intervalSeconds: 300, windowSeconds: 600, maxLookbackSeconds: 81 * 86_400 }, { intervalSeconds: 1.5, windowSeconds: 3 }]) {
    assert.throws(() => validateCatchUpConfig(bad));
  }
});

await test('each event type has its own chain that continues from the persisted end after a restart', async () => {
  const store = fakeScans();
  const reports: string[] = [];
  let now = Date.parse('2026-12-11T19:52:10.000Z');
  await createCatchUp(config, store.scans, (line) => reports.push(line), () => now).tick();
  assert.deepEqual(store.begun.map((item) => window(item.query).eventType), [...catchUpEventTypes]);
  assert.ok(store.begun.every((item) => item.epoch === catchUpEpoch));
  assert.equal(new Set(store.begun.map((item) => item.scanId)).size, 3);
  // A first start cannot tell itself from a long outage, so it reads the whole lookback once.
  assert.deepEqual(window(store.begun[0]?.query), {
    from: '2026-12-08T19:45:00.000Z', to: '2026-12-11T19:50:00.000Z', eventType: 'transaction.completed',
  });
  assert.equal(reports.filter((line) => line.includes('scanning the whole lookback')).length, 3);

  // A restart at the next boundary reads the saved end; the window starts one overlap before it.
  now += 5 * minute;
  store.begun.length = 0;
  await createCatchUp(config, store.scans, () => undefined, () => now).tick();
  assert.deepEqual(window(store.begun[0]?.query).from, '2026-12-11T19:45:00.000Z');
  assert.deepEqual(window(store.begun[0]?.query).to, '2026-12-11T19:55:00.000Z');

  // A restart inside the same interval admits nothing new.
  store.begun.length = 0;
  await createCatchUp(config, store.scans, () => undefined, () => now + minute).tick();
  assert.equal(store.begun.length, 0);

  // A restart after a 40 minute outage covers the whole outage from the saved end.
  now += 40 * minute;
  store.begun.length = 0;
  await createCatchUp(config, store.scans, () => undefined, () => now).tick();
  assert.deepEqual(window(store.begun[0]?.query), {
    from: '2026-12-11T19:50:00.000Z', to: '2026-12-11T20:35:00.000Z', eventType: 'transaction.completed',
  });
  assert.equal(store.begun[0]?.scanId, catchUpScanId('transaction.completed', '2026-12-11T20:35:00.000Z'));
});

await test('gap checkpoints are retried with exponential backoff from the SDK failure record', async () => {
  const store = fakeScans();
  const reports: string[] = [];
  let now = Date.parse('2026-12-11T19:52:10.000Z');
  const catchUp = createCatchUp(config, store.scans, (line) => reports.push(line), () => now);
  await catchUp.tick();
  const [completed, ...others] = store.begun.map((item) => item.scanId);
  assert.ok(completed !== undefined);
  for (const scanId of others) store.saved.set(scanId, { ...store.saved.get(scanId)!, status: 'complete' });
  const gap = (failureCount: number): void => {
    store.saved.set(completed, {
      ...store.saved.get(completed)!, status: 'gap', issue: 'source_read_failed', failureCount,
      lastFailure: { at: new Date(now).toISOString(), reason: 'source_read_failed' },
    });
  };
  gap(1);
  now += minute;
  await catchUp.tick();
  assert.deepEqual(store.retried, [], 'first retry waits one interval');
  assert.ok(reports.includes('Catch-up scan gaps open: 1\n'));
  now += 4 * minute;
  await catchUp.tick();
  assert.deepEqual(store.retried, [completed]);

  gap(3);
  now += 15 * minute;
  await catchUp.tick();
  assert.equal(store.retried.length, 1, 'third failure waits four intervals');
  now += 5 * minute;
  await catchUp.tick();
  assert.equal(store.retried.length, 2);

  // The delay is capped, so a long-failing scan is still retried every six hours.
  gap(40);
  now += 6 * 60 * minute;
  await catchUp.tick();
  assert.equal(store.retried.length, 3);
});

await test('a restart keeps retrying a gap older than the chain head', async () => {
  const store = fakeScans();
  let now = Date.parse('2026-12-11T19:52:10.000Z');
  const first = createCatchUp(config, store.scans, () => undefined, () => now);
  await first.tick();
  now += 5 * minute;
  await first.tick();
  await first.stop();
  // Every window finished except the older 19:50 adjustment window, which ended in a gap.
  const oldGap = catchUpScanId('adjustment.created', '2026-12-11T19:50:00.000Z');
  for (const [scanId, checkpoint] of store.saved) store.saved.set(scanId, { ...checkpoint, status: 'complete' });
  store.saved.set(oldGap, {
    ...store.saved.get(oldGap)!, status: 'gap', issue: 'source_read_failed', failureCount: 1,
    lastFailure: { at: new Date(now).toISOString(), reason: 'source_read_failed' },
  });

  // The restarted chain head is the 19:55 window, yet the older gap keeps the same backoff.
  now += minute;
  const restarted = createCatchUp(config, store.scans, () => undefined, () => now);
  await restarted.tick();
  assert.deepEqual(store.retried, [], 'first retry still waits one interval');
  now += 4 * minute;
  await restarted.tick();
  assert.deepEqual(store.retried, [oldGap]);
  assert.equal(window(store.begun.at(-1)?.query).from, '2026-12-11T19:50:00.000Z');
});

await test('stop waits a bounded time for a stuck admission and ends future ticks', async () => {
  const store = fakeScans(true);
  const reports: string[] = [];
  const catchUp = createCatchUp(config, store.scans, (line) => reports.push(line), () => Date.parse('2026-12-11T19:52:10.000Z'));
  void catchUp.tick();
  await new Promise((resolve) => setImmediate(resolve));
  const started = Date.now();
  await catchUp.stop(50);
  assert.ok(Date.now() - started < 5_000);
  assert.ok(reports.includes('Catch-up stop timed out; saved SDK scans resume after restart\n'));
  const before = store.begun.length;
  await catchUp.tick();
  assert.equal(store.begun.length, before, 'no scan after stop');
});

await test('the SDK reconciler accepts every window and a gap closes after one backoff retry', async () => {
  const scope: PaymentScope = { applicationId: 'native-test', provider: 'paddle', paymentAccountId: 'merchant-test', environment: 'sandbox' };
  const store = new MemoryPaymentStore();
  let now = Date.parse('2026-12-11T19:52:10.000Z');
  let failNextRead = true;
  const reconciler = createPaymentReconciler({
    scope, store, now: () => new Date(now).toISOString(),
    source: {
      scope,
      async readPage() {
        if (failNextRead) {
          failNextRead = false;
          return { kind: 'failed', reason: 'source_read_failed' };
        }
        return { kind: 'page', inputs: [], hasMore: false };
      },
    },
  });
  const catchUp = createCatchUp(config, {
    begin: (scanId, epoch, query) => reconciler.beginScan({ scanId, epoch, query }),
    read: (scanId) => store.readCheckpoint(scope, scanId),
    retry: (checkpoint) => reconciler.retryScan(checkpoint),
  }, () => undefined, () => now);
  await catchUp.tick();
  const completedId = catchUpScanId('transaction.completed', '2026-12-11T19:50:00.000Z');
  // The SDK worker performs the read; a failed read leaves a durable gap.
  await reconciler.resumeScan(completedId);
  assert.equal((await store.readCheckpoint(scope, completedId))?.status, 'gap');
  now += 5 * minute;
  await catchUp.tick();
  assert.equal((await store.readCheckpoint(scope, completedId))?.status, 'running');
  await reconciler.resumeScan(completedId);
  assert.equal((await store.readCheckpoint(scope, completedId))?.status, 'complete');
  const adjustments = await store.readCheckpoint(scope, catchUpScanId('adjustment.updated', '2026-12-11T19:55:00.000Z'));
  assert.equal(adjustments?.query?.kind === 'events' ? adjustments.query.eventType : undefined, 'adjustment.updated');
});

import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ReconciliationQuery } from '@agent-teams/payments-core';
import { catchUpEpoch, catchUpWindow, startCatchUpScans, validateCatchUpConfig } from '../catch-up.js';

// catch-up.test.ts checks the periodic window arithmetic and scheduling without
// a provider. A real completed payment whose event was not yet listed when the
// immediate webhook scan ran must be picked up by a later overlapping window.

const config = { intervalSeconds: 300, windowSeconds: 900 };

await test('aligned windows overlap and keep a stable identity inside one interval', () => {
  const at = Date.parse('2026-12-11T19:52:10.000Z');
  const first = catchUpWindow(config, at);
  const again = catchUpWindow(config, at + 60_000);
  const next = catchUpWindow(config, at + 300_000);
  assert.equal(first.scanId, again.scanId);
  assert.deepEqual(first.query, again.query);
  assert.notEqual(first.scanId, next.scanId);
  assert.equal(first.query.kind, 'events');
  if (first.query.kind !== 'events' || next.query.kind !== 'events') return;
  assert.equal(first.query.to, '2026-12-11T19:50:00.000Z');
  assert.equal(first.query.from, '2026-12-11T19:35:00.000Z');
  assert.equal(first.query.eventType, undefined);
  assert.ok(Date.parse(next.query.from) < Date.parse(first.query.to), 'consecutive windows must overlap');
  // An event at 19:38 that the immediate scan missed is inside the first catch-up window.
  const missed = Date.parse('2026-12-11T19:38:11.933Z');
  assert.ok(Date.parse(first.query.from) < missed && missed < Date.parse(first.query.to));
});

await test('configuration must overlap within bounds', () => {
  assert.deepEqual(validateCatchUpConfig({ intervalSeconds: 300, windowSeconds: 900 }), config);
  // Every extra overlap republishes unchanged evidence, so the window is capped at four intervals.
  for (const bad of [null, [], { intervalSeconds: 300, windowSeconds: 300 }, { intervalSeconds: 10, windowSeconds: 60 },
    { intervalSeconds: 300, windowSeconds: 1201 }, { intervalSeconds: 1.5, windowSeconds: 900 }]) {
    assert.throws(() => validateCatchUpConfig(bad));
  }
});

await test('ticks admit one scan now and one per interval, survive failures, skip while busy and stop cleanly', async (t) => {
  t.mock.timers.enable({ apis: ['setInterval'] });
  const settle = async (): Promise<void> => new Promise((resolve) => setImmediate(resolve));
  let now = Date.parse('2026-12-11T19:52:10.000Z');
  const calls: { scanId: string; epoch: string; query: ReconciliationQuery }[] = [];
  const reports: string[] = [];
  let fail = true;
  let release: (() => void) | undefined;
  const stop = startCatchUpScans(config, (scanId, epoch, query) => {
    calls.push({ scanId, epoch, query });
    if (fail) {
      fail = false;
      throw new Error('provider scan is not qualified');
    }
    return new Promise((resolve) => {
      release = () => resolve({ kind: 'saved' });
    });
  }, (line) => reports.push(line), () => now);
  await settle();
  assert.equal(calls.length, 1);
  assert.equal(calls[0]?.epoch, catchUpEpoch);
  now += 300_000;
  t.mock.timers.tick(300_000);
  await settle();
  assert.equal(calls.length, 2);
  assert.notEqual(calls[0]?.scanId, calls[1]?.scanId);
  now += 300_000;
  t.mock.timers.tick(300_000);
  await settle();
  assert.equal(calls.length, 2, 'a tick waits for the slow admission');
  const stopping = stop();
  release?.();
  await stopping;
  assert.deepEqual(reports, ['Catch-up scan admission failed; the next window retries\n']);
  t.mock.timers.tick(900_000);
  await settle();
  assert.equal(calls.length, 2, 'no scan after stop');
});

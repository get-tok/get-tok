import type { ReconciliationQuery } from '@agent-teams/payments-core';

// catch-up.ts schedules overlapping read-only Paddle event scans for an enabled
// host. A completed-webhook scan runs right after intake and can finish empty
// when Paddle's event listing has not caught up yet; the transaction then stays
// incomplete and no native period is granted. Periodic windows close that gap
// with the SDK's own durable scan owner. Each window has a stable identity
// derived from its bounds, so restarts and repeated ticks reuse the same
// checkpoint instead of creating new cursors. Scans only read provider history;
// they never dispatch a payment mutation or grant anything by themselves.

/** CatchUpScanConfig bounds the periodic overlapping event windows in whole seconds. */
export type CatchUpScanConfig = Readonly<{
  intervalSeconds: number; // Tick period and window end alignment.
  windowSeconds: number; // Lookback length; must exceed the interval to overlap.
}>;

/** CatchUpReconcile is the host's existing scoped scan admission. */
export type CatchUpReconcile = (scanId: string, epoch: string, query: ReconciliationQuery) => Promise<{ kind: string }>;

/** catchUpEpoch names the query semantics; changing the query shape needs a new epoch. */
export const catchUpEpoch = 'periodic-catch-up-v1';

/** catchUpMaxOverlap bounds how many windows observe one event. Payments SDK 0.5.1
 * publishes a new evidence revision, and GetTok retains a receipt, for every scan
 * observation even when nothing changed, so each extra overlap multiplies callbacks.
 */
export const catchUpMaxOverlap = 4;

/** validateCatchUpConfig accepts bounded integer settings where windows overlap. */
export function validateCatchUpConfig(value: unknown): CatchUpScanConfig {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) throw new TypeError('Invalid catch-up scan configuration');
  const interval = Reflect.get(value, 'intervalSeconds');
  const window = Reflect.get(value, 'windowSeconds');
  if (!Number.isSafeInteger(interval) || interval < 30 || interval > 3600 ||
      !Number.isSafeInteger(window) || window <= interval || window > interval * catchUpMaxOverlap) {
    throw new RangeError('Catch-up scan windows must overlap within bounded intervals');
  }
  return { intervalSeconds: interval, windowSeconds: window };
}

/** catchUpWindow returns the aligned window for one tick and its stable scan identity. */
export function catchUpWindow(config: CatchUpScanConfig, nowMilliseconds: number): { scanId: string; query: ReconciliationQuery } {
  const interval = config.intervalSeconds * 1000;
  const end = Math.floor(nowMilliseconds / interval) * interval;
  const to = new Date(end).toISOString();
  const from = new Date(end - config.windowSeconds * 1000).toISOString();
  return {
    scanId: `catch-up-${config.windowSeconds}-${to}`,
    query: { kind: 'events', from, to, perPage: 100, purpose: 'catch_up', queryVersion: 'paddle-events/1' },
  };
}

/** startCatchUpScans admits one window immediately and then one per interval.
 * Admission failures are reported without payloads and retried on the next tick;
 * an earlier window that is already saved is reused by the SDK. A tick that finds
 * the previous admission still running is skipped, since the next window overlaps
 * it. The returned stop function cancels future ticks and waits for an admission
 * already in flight.
 */
export function startCatchUpScans(config: CatchUpScanConfig, reconcile: CatchUpReconcile,
  report: (line: string) => void, now: () => number = Date.now): () => Promise<void> {
  let stopped = false;
  let inFlight: Promise<void> | undefined;
  const tick = (): void => {
    if (stopped || inFlight !== undefined) return;
    const { scanId, query } = catchUpWindow(config, now());
    // The host throws synchronously when no provider scan is qualified; report it like any failed admission.
    inFlight = Promise.resolve().then(() => reconcile(scanId, catchUpEpoch, query)).then((result) => {
      if (result.kind !== 'saved') report(`Catch-up scan admission returned ${result.kind}\n`);
    }, () => {
      report('Catch-up scan admission failed; the next window retries\n');
    }).finally(() => {
      inFlight = undefined;
    });
  };
  tick();
  const timer = setInterval(tick, config.intervalSeconds * 1000);
  timer.unref();
  return async () => {
    stopped = true;
    clearInterval(timer);
    await inFlight;
  };
}

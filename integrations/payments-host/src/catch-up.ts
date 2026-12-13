import { nextReconciliationWindow } from '@agent-teams/payments-core';
import type { ReconciliationQuery, ScanCheckpoint } from '@agent-teams/payments-core';

// catch-up.ts schedules read-only Paddle event scans for an enabled host. A
// completed-webhook scan runs right after intake and can finish empty when
// Paddle's event listing has not caught up yet; the transaction then stays
// incomplete and no native period is granted. Periodic windows close that gap
// through the SDK's own durable scan owner.
//
// Each event type has its own chain of windows. A window ends on an interval
// boundary and starts one overlap before the previous window's end, computed by
// the SDK's nextReconciliationWindow. The previous end is not kept in a separate
// cursor: it is the `to` of the newest saved SDK checkpoint in the chain, found
// again after a restart by reading the deterministic window identities. Scans
// only read provider history; they never dispatch a payment mutation or grant
// anything by themselves. Gap checkpoints are redriven with bounded backoff,
// including gaps within the lookback that a restart finds again.

/** CatchUpScanConfig bounds the periodic windows in whole seconds. */
export type CatchUpScanConfig = Readonly<{
  intervalSeconds: number; // Tick period and window end alignment.
  windowSeconds: number; // Steady-state window: one interval plus the overlap.
  maxLookbackSeconds?: number; // Furthest restart catch-up; older history needs an operator sweep.
}>;

/** CatchUpScans is the host's scoped SDK scan capability. */
export type CatchUpScans = Readonly<{
  begin: (scanId: string, epoch: string, query: ReconciliationQuery) => Promise<{ kind: string }>;
  read: (scanId: string) => Promise<ScanCheckpoint | undefined>;
  retry: (checkpoint: ScanCheckpoint) => Promise<{ kind: string }>;
}>;

/** catchUpEpoch names the query semantics; changing the query shape needs a new epoch. */
export const catchUpEpoch = 'periodic-catch-up-v2';

/** catchUpEventTypes are scanned separately: completions grant, adjustments hold. */
export const catchUpEventTypes = ['transaction.completed', 'adjustment.created', 'adjustment.updated'] as const;

/** catchUpMaxOverlap bounds how many windows observe one event. The Payments SDK
 * publishes a new evidence revision, and GetTok retains a receipt, for every scan
 * observation even when nothing changed, so each extra overlap multiplies callbacks.
 * This was measured on 0.5.1; the 0.6.0, 0.7.0 and 0.8.0 changelogs leave it unchanged.
 */
export const catchUpMaxOverlap = 4;

const day = 24 * 3600;
const defaultLookbackSeconds = 3 * day;
// Paddle keeps events for 90 days; stay clear of that edge.
const maxLookbackLimitSeconds = 80 * day;
const maxBackoffSeconds = 6 * 3600;
const probeBatch = 24;
const maxTrackedScans = 512;

/** validateCatchUpConfig accepts bounded integer settings where windows overlap by at least one interval. */
export function validateCatchUpConfig(value: unknown): CatchUpScanConfig {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) throw new TypeError('Invalid catch-up scan configuration');
  const interval = Reflect.get(value, 'intervalSeconds');
  const window = Reflect.get(value, 'windowSeconds');
  const lookback = Reflect.get(value, 'maxLookbackSeconds') ?? defaultLookbackSeconds;
  if (!Number.isSafeInteger(interval) || interval < 30 || interval > 3600 ||
      !Number.isSafeInteger(window) || window < interval * 2 || window > interval * catchUpMaxOverlap ||
      !Number.isSafeInteger(lookback) || lookback < window || lookback > maxLookbackLimitSeconds) {
    throw new RangeError('Catch-up scan windows must overlap within bounded intervals');
  }
  return { intervalSeconds: interval, windowSeconds: window, maxLookbackSeconds: lookback };
}

/** catchUpScanId is the deterministic identity of one event-type window ending at `to`. */
export function catchUpScanId(eventType: string, to: string): string {
  return `catch-up-${eventType}-${to}`;
}

/** CatchUp exposes one tick for the scheduler and tests, plus a bounded stop. */
export type CatchUp = Readonly<{
  tick: () => Promise<void>;
  stop: (timeoutMilliseconds?: number) => Promise<void>;
}>;

/** createCatchUp builds the window chains without starting a timer. */
export function createCatchUp(config: CatchUpScanConfig, scans: CatchUpScans,
  report: (line: string) => void, now: () => number = Date.now): CatchUp {
  const interval = config.intervalSeconds * 1000;
  const overlap = (config.windowSeconds - config.intervalSeconds) * 1000;
  const lookback = (config.maxLookbackSeconds ?? defaultLookbackSeconds) * 1000;
  const heads = new Map<string, number>(); // Newest saved window end per event type.
  const tracked = new Set<string>(); // Admitted scans not yet seen complete.
  let stopped = false;
  let inFlight: Promise<void> | undefined;
  let dropped = 0; // Unfinished scans evicted from tracking since the last report.

  const track = (scanId: string): void => {
    tracked.add(scanId);
    if (tracked.size > maxTrackedScans) {
      const oldest = tracked.values().next().value;
      if (oldest !== undefined) tracked.delete(oldest);
      dropped += 1;
    }
  };

  // restore reads one chain back after a restart: every boundary within the
  // lookback, newest first. The newest saved window is the chain head, and every
  // unfinished window is tracked, so a gap older than the head is still retried.
  // Reads stop at the lookback, so a longer outage is reported by admit.
  const restore = async (eventType: string, end: number): Promise<number | undefined> => {
    let head: number | undefined;
    const unfinished: string[] = [];
    for (let offset = 0; offset <= lookback; offset += probeBatch * interval) {
      const ends: number[] = [];
      for (let step = offset; step < offset + probeBatch * interval && step <= lookback; step += interval) ends.push(end - step);
      const found = await Promise.all(ends.map((to) => scans.read(catchUpScanId(eventType, new Date(to).toISOString()))));
      found.forEach((checkpoint, index) => {
        if (checkpoint === undefined) return;
        head ??= ends[index];
        if (checkpoint.status !== 'complete') unfinished.push(checkpoint.scanId);
      });
    }
    // Oldest first, the same order later admissions are tracked in.
    for (const scanId of unfinished.reverse()) track(scanId);
    return head;
  };

  const admit = async (eventType: string, end: number): Promise<void> => {
    let previous = heads.get(eventType);
    if (previous === undefined) {
      previous = await restore(eventType, end);
      if (previous === undefined) {
        // A first start and an outage longer than the lookback look the same here,
        // so the whole lookback is read once rather than risking a silent hole.
        report(`No earlier ${eventType} catch-up window within the lookback; scanning the whole lookback\n`);
        previous = end - lookback;
      }
    }
    if (previous >= end) {
      heads.set(eventType, previous);
      return;
    }
    if (end - previous > lookback) {
      // History older than the lookback needs an operator retention sweep.
      report(`Catch-up for ${eventType} skipped history older than the lookback\n`);
      previous = end - lookback;
    }
    const window = nextReconciliationWindow({
      previousTo: new Date(previous).toISOString(),
      to: new Date(end).toISOString(),
      overlapMilliseconds: overlap,
    });
    const scanId = catchUpScanId(eventType, window.to);
    const result = await scans.begin(scanId, catchUpEpoch, {
      kind: 'events', from: window.from, to: window.to, eventType, perPage: 100, purpose: 'catch_up', queryVersion: 'paddle-events/1',
    });
    if (result.kind !== 'saved') {
      // The chain does not advance, so the next window starts from the same previous end.
      report(`Catch-up ${eventType} admission returned ${result.kind}\n`);
      heads.set(eventType, previous);
      return;
    }
    heads.set(eventType, end);
    track(scanId);
  };

  // redrive retries gap checkpoints after exponential backoff based on the SDK's
  // own failure count and time, capped so a lasting outage is retried regularly.
  const redrive = async (): Promise<void> => {
    let gaps = 0;
    for (const scanId of [...tracked]) {
      const checkpoint = await scans.read(scanId);
      if (checkpoint === undefined || checkpoint.status === 'complete') {
        tracked.delete(scanId);
        continue;
      }
      if (checkpoint.status !== 'gap') continue;
      gaps += 1;
      const failures = Math.max(1, checkpoint.failureCount ?? 1);
      const delay = Math.min(interval * 2 ** Math.min(failures - 1, 20), maxBackoffSeconds * 1000);
      const failedAt = Date.parse(checkpoint.lastFailure?.at ?? '');
      if (Number.isFinite(failedAt) && now() < failedAt + delay) continue;
      report(`Catch-up scan gap ${scanId} (${checkpoint.issue ?? 'unknown'}, ${failures} failures); retrying\n`);
      const result = await scans.retry(checkpoint);
      if (result.kind !== 'saved') report(`Catch-up gap retry returned ${result.kind}\n`);
    }
    if (gaps !== 0) report(`Catch-up scan gaps open: ${gaps}\n`);
    if (dropped !== 0) report(`Catch-up stopped tracking ${dropped} oldest unfinished scans; check SDK scan gaps\n`);
    dropped = 0;
  };

  const run = async (): Promise<void> => {
    const end = Math.floor(now() / interval) * interval;
    for (const eventType of catchUpEventTypes) {
      if (stopped) return;
      try {
        await admit(eventType, end);
      } catch {
        report(`Catch-up ${eventType} admission failed; the next window retries\n`);
      }
    }
    try {
      await redrive();
    } catch {
      report('Catch-up gap check failed; the next tick retries\n');
    }
  };

  return {
    // A tick that finds the previous one still running is skipped; the chain keeps
    // its previous end, so the next window still starts from it.
    tick() {
      if (stopped) return Promise.resolve();
      if (inFlight !== undefined) return inFlight;
      inFlight = run().finally(() => {
        inFlight = undefined;
      });
      return inFlight;
    },
    async stop(timeoutMilliseconds = 10_000) {
      stopped = true;
      const pending = inFlight;
      if (pending === undefined) return;
      let timer: NodeJS.Timeout | undefined;
      const timedOut = await Promise.race([
        pending.then(() => false),
        new Promise<boolean>((resolve) => {
          timer = setTimeout(() => resolve(true), timeoutMilliseconds);
        }),
      ]);
      clearTimeout(timer);
      if (timedOut) report('Catch-up stop timed out; saved SDK scans resume after restart\n');
    },
  };
}

/** startCatchUpScans runs one tick now and then one per interval. The returned
 * stop function cancels future ticks and waits a bounded time for a running one.
 */
export function startCatchUpScans(config: CatchUpScanConfig, scans: CatchUpScans,
  report: (line: string) => void, now: () => number = Date.now): (timeoutMilliseconds?: number) => Promise<void> {
  const catchUp = createCatchUp(config, scans, report, now);
  void catchUp.tick();
  const timer = setInterval(() => void catchUp.tick(), config.intervalSeconds * 1000);
  timer.unref();
  return async (timeoutMilliseconds) => {
    clearInterval(timer);
    await catchUp.stop(timeoutMilliseconds);
  };
}

/**
 * The live stream of the demo. Timers stand in for the server-sent events of the API. What is
 * sent depends on the seed, the clock and how many events went before, never on Math.random().
 */

import type { AdminStreamEvent } from '../types';
import { derive } from './aggregates';
import type { DemoOptions } from './contract';
import { makeRoutingEvent } from './incidents';
import { arrivedSlot, measurementAt } from './measurements';
import { createRng, DEFAULT_SEED, iso, mix } from './rng';
import { overviewStats } from './routes-public';
import { getWorld, syncWorld, touch } from './world';

const PUBLIC_STREAM_PATH = '/api/v1/stream';
const ADMIN_STREAM_PATH = '/api/admin/v1/stream';

export function openDemoStream(
  path: string,
  onEvent: (event: AdminStreamEvent) => void,
  options: DemoOptions = {},
): () => void {
  const admin = path === ADMIN_STREAM_PATH;
  if (!admin && path !== PUBLIC_STREAM_PATH) return () => {};

  const clock = options.now ?? Date.now;
  const seed = options.seed ?? DEFAULT_SEED;
  const rng = createRng(mix(seed, 'stream', path));
  const intervals: ReturnType<typeof setInterval>[] = [];
  let routingTimer: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;

  const world = () => {
    const now = clock();
    const current = getWorld(seed, now);
    syncWorld(current, now);
    return { now, current };
  };
  const every = (ms: number, tick: () => void) => {
    intervals.push(
      setInterval(() => {
        if (!stopped) tick();
      }, ms),
    );
  };

  every(15_000, () => onEvent({ event: 'heartbeat', data: { at: iso(clock()) } }));

  every(5000, () => {
    const { now, current } = world();
    onEvent({ event: 'stats', data: overviewStats(current, now) });
  });

  every(2000, () => {
    const { current } = world();
    const cells = derive(current).cells.filter((cell) => cell.online > 0);
    if (cells.length === 0) return;
    const count = rng.int(4, 10);
    const seen = new Set<string>();
    const data: { cell_id: string; results: number }[] = [];
    for (let i = 0; i < count; i += 1) {
      const cell = rng.pick(cells);
      if (seen.has(cell.id)) continue;
      seen.add(cell.id);
      data.push({ cell_id: cell.id, results: Math.max(1, Math.round(cell.online * rng.float(0.2, 0.9))) });
    }
    onEvent({ event: 'cell_activity', data });
  });

  const scheduleRouting = () => {
    routingTimer = setTimeout(() => {
      if (stopped) return;
      const { now, current } = world();
      onEvent({ event: 'routing', data: makeRoutingEvent(current, rng, now) });
      scheduleRouting();
    }, rng.int(20, 40) * 1000);
  };
  scheduleRouting();

  if (admin) {
    every(3000, () => {
      const { now, current } = world();
      for (let attempt = 0; attempt < 8; attempt += 1) {
        const index = rng.int(0, current.nodes.length - 1);
        const node = current.nodes[index];
        const nodeClock = current.clocks[index];
        if (!node || !nodeClock || (node.status !== 'online' && node.status !== 'degraded')) continue;
        // The node reports now. Its later heartbeats follow from this moment.
        nodeClock.phase = now % nodeClock.interval;
        node.last_heartbeat_at = iso(now);
        if (rng.chance(0.12)) {
          const degrade = node.status === 'online';
          node.status = degrade ? 'degraded' : 'online';
          node.health = degrade ? 'measurements_failing' : 'ok';
          node.status_reason = degrade ? 'Error rate is above 20 % over the last hour.' : '';
          touch(current);
        }
        onEvent({
          event: 'node',
          data: { id: node.id, name: node.name, status: node.status, health: node.health, last_heartbeat_at: node.last_heartbeat_at },
        });
        return;
      }
    });

    every(2000, () => {
      const { now, current } = world();
      const row = measurementAt(current, arrivedSlot(now));
      if (row) onEvent({ event: 'measurement', data: row });
    });
  }

  return () => {
    stopped = true;
    for (const interval of intervals) clearInterval(interval);
    clearTimeout(routingTimer);
  };
}

import type { AdminStreamEvent } from '../types';
import { openDemoStream } from './index';
import { demoClient, TEST_NOW } from './testkit';
import { resetDemoWorlds } from './world';

const PUBLIC_PATH = '/api/v1/stream';
const ADMIN_PATH = '/api/admin/v1/stream';

/** Runs a stream for the given time on the fake clock and returns what it sent. */
function run(path: string, seed: number, ms: number): AdminStreamEvent[] {
  resetDemoWorlds();
  vi.setSystemTime(TEST_NOW);
  const events: AdminStreamEvent[] = [];
  const stop = openDemoStream(path, (event) => events.push(event), { seed, now: () => Date.now() });
  vi.advanceTimersByTime(ms);
  stop();
  return events;
}

function count(events: AdminStreamEvent[], kind: AdminStreamEvent['event']): number {
  return events.filter((event) => event.event === kind).length;
}

describe('demo stream', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('sends public events at their intervals', () => {
    const events = run(PUBLIC_PATH, 51, 120_000);
    expect(count(events, 'heartbeat')).toBe(8);
    expect(count(events, 'stats')).toBe(24);
    expect(count(events, 'cell_activity')).toBe(60);
    expect(count(events, 'routing')).toBeGreaterThanOrEqual(3);
    expect(count(events, 'routing')).toBeLessThanOrEqual(6);
    expect(count(events, 'node')).toBe(0);
    expect(count(events, 'measurement')).toBe(0);
  });

  it('adds node and measurement events on the admin path', () => {
    const events = run(ADMIN_PATH, 51, 60_000);
    expect(count(events, 'node')).toBe(20);
    expect(count(events, 'measurement')).toBeGreaterThan(20);
    expect(count(events, 'heartbeat')).toBe(4);
    for (const event of events) {
      if (event.event === 'node') {
        expect(['online', 'degraded']).toContain(event.data.status);
        expect(event.data.last_heartbeat_at).not.toBeNull();
      }
      if (event.event === 'measurement' && !event.data.success) expect(event.data.latency_ms).toBeNull();
    }
  });

  it('carries the clock in its events', () => {
    const events = run(PUBLIC_PATH, 51, 30_000);
    const heartbeats = events.flatMap((event) => (event.event === 'heartbeat' ? [event.data.at] : []));
    expect(heartbeats).toEqual(['2026-12-04T10:30:15.000Z', '2026-12-04T10:30:30.000Z']);
  });

  it('stops when the returned function is called', () => {
    resetDemoWorlds();
    vi.setSystemTime(TEST_NOW);
    const events: AdminStreamEvent[] = [];
    const stop = openDemoStream(ADMIN_PATH, (event) => events.push(event), { seed: 51, now: () => Date.now() });
    vi.advanceTimersByTime(10_000);
    const seen = events.length;
    expect(seen).toBeGreaterThan(0);
    stop();
    vi.advanceTimersByTime(120_000);
    expect(events).toHaveLength(seen);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('sends the same events for the same seed', () => {
    for (const path of [PUBLIC_PATH, ADMIN_PATH]) {
      const first = run(path, 52, 45_000);
      const second = run(path, 52, 45_000);
      expect(first.length).toBeGreaterThan(30);
      expect(JSON.stringify(second)).toBe(JSON.stringify(first));
      const other = run(path, 53, 45_000);
      expect(JSON.stringify(other.slice(0, 20))).not.toBe(JSON.stringify(first.slice(0, 20)));
    }
  }, 30_000);

  it('never asks Math.random', () => {
    const random = vi.spyOn(Math, 'random');
    run(ADMIN_PATH, 54, 60_000);
    expect(random).not.toHaveBeenCalled();
    random.mockRestore();
  });

  it('ignores a path that is no stream', () => {
    const events: AdminStreamEvent[] = [];
    const stop = openDemoStream('/api/v1/overview', (event) => events.push(event), { seed: 51 });
    vi.advanceTimersByTime(60_000);
    expect(events).toHaveLength(0);
    expect(vi.getTimerCount()).toBe(0);
    stop();
  });

  it('applies status changes of the admin stream to the world', async () => {
    resetDemoWorlds();
    vi.setSystemTime(TEST_NOW);
    const changed = new Map<string, string>();
    const stop = openDemoStream(
      ADMIN_PATH,
      (event) => {
        if (event.event === 'node') changed.set(event.data.id, event.data.status);
      },
      { seed: 55, now: () => Date.now() },
    );
    vi.advanceTimersByTime(300_000);
    stop();
    vi.useRealTimers();
    const client = demoClient(55, undefined, () => TEST_NOW + 300_000);
    let checked = 0;
    for (const [id, status] of [...changed].slice(0, 25)) {
      expect((await client.admin.nodes.get(id)).data.status).toBe(status);
      checked += 1;
    }
    expect(checked).toBeGreaterThan(10);
  }, 30_000);
});

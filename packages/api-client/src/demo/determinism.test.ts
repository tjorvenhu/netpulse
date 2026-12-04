import type { createApiClient } from '../client';
import { demoClient, TEST_NOW } from './testkit';
import { getWorld, resetDemoWorlds } from './world';

type Client = ReturnType<typeof createApiClient>;

const SNAPSHOTS: [name: string, read: (client: Client) => Promise<unknown>][] = [
  ['overview', (client) => client.public.overview()],
  ['admin nodes, page 1', (client) => client.admin.nodes.list()],
  ['timeseries availability 24h', (client) => client.public.timeseries('availability', { range: '24h' })],
  ['community overview', (client) => client.public.community.overview()],
  ['leaderboard', (client) => client.public.community.leaderboard()],
  ['admin overview', (client) => client.admin.overview()],
  ['incidents', (client) => client.public.incidents.list()],
  ['measurements', (client) => client.admin.measurements.list()],
];

async function snapshot(seed: number): Promise<string[]> {
  const client = demoClient(seed);
  const out: string[] = [];
  for (const [, read] of SNAPSHOTS) out.push(JSON.stringify(await read(client)));
  return out;
}

describe('determinism', () => {
  it('builds the same world again after the memo was dropped', async () => {
    const first = await snapshot(11);
    resetDemoWorlds();
    const second = await snapshot(11);
    SNAPSHOTS.forEach(([name], index) => {
      expect(second[index], name).toBe(first[index]);
    });
  });

  it('answers two transports with the same seed and clock identically', async () => {
    expect(await snapshot(12)).toEqual(await snapshot(12));
  });

  it('changes the data with the seed', async () => {
    const first = await snapshot(11);
    const other = await snapshot(13);
    SNAPSHOTS.forEach(([name], index) => {
      expect(other[index], name).not.toBe(first[index]);
    });
  });

  it('keeps one world per seed and day at module level', () => {
    expect(getWorld(11, TEST_NOW)).toBe(getWorld(11, TEST_NOW + 60_000));
    expect(getWorld(11, TEST_NOW)).not.toBe(getWorld(13, TEST_NOW));
  });

  it('moves live values with the clock and leaves the fleet as it is', async () => {
    const early = await demoClient(11, undefined, () => TEST_NOW).public.overview();
    const late = await demoClient(11, undefined, () => TEST_NOW + 30 * 60_000).public.overview();
    expect(late.meta.generated_at).not.toBe(early.meta.generated_at);
    expect(late.data.stats.nodes_online).toBe(early.data.stats.nodes_online);
    expect(late.data.stats.measurements_today).toBeGreaterThan(early.data.stats.measurements_today ?? 0);
  });

  it('never asks Math.random', async () => {
    const random = vi.spyOn(Math, 'random');
    resetDemoWorlds();
    await snapshot(14);
    expect(random).not.toHaveBeenCalled();
    random.mockRestore();
  });
});

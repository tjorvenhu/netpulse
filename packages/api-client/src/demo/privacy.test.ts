import { describe, expect, it } from 'vitest';

import { derive } from './aggregates';
import { Gate, MIN_GROUP, passes } from './privacy';
import { demoClient, TEST_NOW } from './testkit';
import { getWorld } from './world';

const SEED = 31;
const client = demoClient(SEED);

describe('minimum group in the demo', () => {
  it('applies the rule of the server', () => {
    expect(passes(3, 0, 0)).toBe(true);
    expect(passes(3, 3, 3)).toBe(true);
    expect(passes(3, 5, 2)).toBe(false);
    expect(passes(3, 2, 2)).toBe(false);
    const gate = new Gate(3);
    expect(gate.allows('c:IS')).toBe(true);
    gate.add('c:IS', 'u:a', false);
    gate.add('c:IS', 'p', true);
    expect(gate.allows('c:IS')).toBe(false);
    gate.add('c:IS', 'u:b', false);
    gate.add('c:IS', 'u:c', false);
    expect(gate.allows('c:IS')).toBe(true);
  });

  it('withholds small countries and networks everywhere it lists them', async () => {
    await client.public.countries.list();
    const derived = derive(getWorld(SEED, TEST_NOW));
    const small = derived.countries
      .filter((country) => country.suppressed)
      .map((country) => country.code);
    const smallNetworks = derived.networks
      .filter((network) => network.suppressed)
      .map((network) => network.asn);
    // The demo world must hold small groups, or this test proves nothing.
    expect(small.length).toBeGreaterThan(0);
    expect(smallNetworks.length).toBeGreaterThan(0);

    const list = await client.public.countries.list();
    expect(list.data.some((country) => small.includes(country.code))).toBe(false);
    expect(list.meta.privacy).toEqual({ min_group: MIN_GROUP, suppressed: small.length });

    const detail = await client.public.countries.get(small[0] ?? '');
    expect(detail.data.suppressed).toBe(true);
    expect(detail.data.nodes_online).toBe(0);
    expect(detail.data.median_latency_ms).toBeNull();
    expect([detail.data.regions, detail.data.providers, detail.data.dns]).toEqual([[], [], []]);
    expect(detail.meta.coverage?.nodes_reporting).toBe(0);
    expect(detail.meta.privacy?.suppressed).toBe(1);

    const globe = await client.public.globe();
    expect(globe.data.countries.some((country) => small.includes(country.code))).toBe(false);
    for (const cell of globe.data.cells) {
      if (cell.id.startsWith('c-')) expect(small).not.toContain(cell.country);
    }

    const network = await client.public.networks.get(smallNetworks[0] ?? 0);
    expect(network.data.suppressed).toBe(true);
    expect(network.data.nodes_online).toBe(0);
    expect(network.data.by_ip_version).toEqual([]);

    const explore = await client.public.measurements({
      group_by: ['country'],
      metric: ['nodes', 'measurements'],
    });
    expect(
      explore.data.rows.some((row) => row.country !== null && small.includes(row.country)),
    ).toBe(false);
  });

  it('names the groups of one of the demo user', async () => {
    const dashboard = await client.public.contributor.dashboard();
    const exposure = dashboard.data.exposure;
    expect(exposure).toBeDefined();
    const own = new Set(dashboard.data.nodes.flatMap((node) => node.country ?? []));
    for (const code of exposure?.countries ?? []) expect(own.has(code)).toBe(true);
  });
});

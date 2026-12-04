import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import { demoClient } from './testkit';

const client = demoClient(7);

describe('demo explore (GET /measurements)', () => {
  it('withholds measured values of insufficient groups and keeps the counts', async () => {
    const { data } = await client.public.measurements({
      group_by: ['asn'],
      metric: ['measurements', 'nodes', 'latency_p50', 'success_rate'],
      sort: '-nodes',
      limit: 200,
    });
    expect(data.rows.length).toBeGreaterThan(0);
    for (const row of data.rows) {
      expect(row.asn).not.toBeNull();
      expect(row.country).toBeNull();
      expect(row.values.nodes).toBe(row.nodes);
      expect(typeof row.values.measurements).toBe('number');
      if (row.coverage_level === 'insufficient') {
        expect(row.values.latency_p50).toBeNull();
        expect(row.values.success_rate).toBeNull();
      }
    }
  });

  it('sorts by nodes and marks a cut list as truncated', async () => {
    const { data } = await client.public.measurements({ group_by: ['country'], sort: '-nodes', limit: 3 });
    expect(data.rows).toHaveLength(3);
    expect(data.truncated).toBe(true);
    const nodes = data.rows.map((row) => row.nodes);
    expect([...nodes].sort((a, b) => b - a)).toEqual(nodes);
  });

  it('returns series over time in time order', async () => {
    const { data } = await client.public.measurements({ group_by: ['time', 'ip_version'], range: '6h' });
    expect(data.group_by).toEqual(['time', 'ip_version']);
    const versions = new Set(data.rows.map((row) => row.ip_version));
    expect(versions).toEqual(new Set([4, 6]));
    expect(data.rows.every((row) => row.time !== null)).toBe(true);
  });

  it('gives throughput rates only where enough tested nodes stand behind them', async () => {
    const metric = ['nodes', 'throughput_mbps', 'throughput_upload_mbps'] as const;
    const total = await client.public.measurements({ metric: [...metric] });
    const all = total.data.rows[0];
    expect(all?.values.throughput_mbps).toBeGreaterThan(0);
    expect(all?.values.throughput_upload_mbps).toBeLessThan(all?.values.throughput_mbps ?? 0);

    const { data } = await client.public.measurements({ group_by: ['asn'], metric: [...metric], limit: 200 });
    expect(data.rows.some((row) => row.values.throughput_mbps === null && row.coverage_level !== 'insufficient')).toBe(true);
    for (const row of data.rows) {
      if (row.coverage_level === 'insufficient') expect(row.values.throughput_mbps).toBeNull();
    }

    const types = await client.public.measurements({ group_by: ['type'], metric: [...metric] });
    for (const row of types.data.rows) {
      if (row.type !== 'throughput') expect(row.values.throughput_mbps).toBeNull();
    }
    const dns = await client.public.measurements({ type: ['dns'], metric: [...metric] });
    expect(dns.data.rows[0]?.values.throughput_mbps).toBeNull();
  });

  it('refuses more than 20 series over time and a time sort without time', async () => {
    await expect(client.public.measurements({ group_by: ['time', 'country'] })).rejects.toBeInstanceOf(ApiError);
    await expect(client.public.measurements({ group_by: ['country'], sort: 'time' })).rejects.toBeInstanceOf(ApiError);
  });
});

describe('demo latency matrix and replay follow the server shapes', () => {
  it('lists cells as pairs and leaves numbers out where coverage is insufficient', async () => {
    const { data } = await client.public.latencyMatrix({ range: '24h' });
    expect(data.regions.length).toBeGreaterThan(0);
    for (const cell of data.cells) {
      expect(data.regions.some((region) => region.code === cell.from)).toBe(true);
      if (cell.state === 'insufficient_data') expect(cell.median_latency_ms).toBeNull();
    }
  });

  it('answers a replay with the time, the snapshot and the globe', async () => {
    const at = new Date(Date.UTC(2026, 11, 4, 8, 0, 0)).toISOString();
    const { data } = await client.public.replay(at);
    expect(data.at).toBe(at);
    expect(data.snapshot_at).not.toBeNull();
    expect(Array.isArray(data.globe.cells)).toBe(true);
    expect(typeof data.stats.nodes_online).toBe('number');
  });
});

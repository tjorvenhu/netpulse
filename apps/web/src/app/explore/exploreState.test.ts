import { describe, expect, it } from 'vitest';

import {
  DEFAULT_GROUPS,
  DEFAULT_SERIES,
  EMPTY_SCOPE,
  fromViewQuery,
  readScope,
  toViewQuery,
  type ExploreState,
} from './exploreState';

const BASE: ExploreState = { tab: 'series', scope: EMPTY_SCOPE, series: DEFAULT_SERIES, groups: DEFAULT_GROUPS };

describe('saved Explore views', () => {
  it.each<[string, ExploreState]>([
    ['series with a scope', { ...BASE, scope: { country: 'DE', asn: 3320, target: 'one.one.one.one', ipVersion: 6, type: 'dns' }, series: { metric: 'latency', range: '7d' } }],
    ['groups by time', { ...BASE, tab: 'groups', groups: { dims: ['asn', 'time'], metrics: ['latency_p95', 'nodes'], sort: '-nodes', range: '30d' } }],
    ['the matrix', { ...BASE, tab: 'matrix' }],
  ])('round trips %s', (_, state) => {
    expect(fromViewQuery(toViewQuery(state), BASE)).toEqual(state);
  });

  it('stores only the parameters of the open tab', () => {
    const query = toViewQuery({ ...BASE, tab: 'groups', scope: { ...EMPTY_SCOPE, country: 'FR' } });
    expect(query).toEqual({
      view: 'groups',
      country: 'FR',
      group_by: ['country'],
      metric: ['measurements', 'success_rate', 'latency_p50', 'nodes'],
      sort: '-measurements',
      range: '24h',
    });
    expect(toViewQuery({ ...BASE, tab: 'matrix', scope: { ...EMPTY_SCOPE, country: 'FR' } })).toEqual({ view: 'matrix' });
  });

  it('falls back to defaults for values it does not know, and keeps the other tab', () => {
    const current: ExploreState = { ...BASE, series: { metric: 'loss', range: '1h' } };
    const state = fromViewQuery(
      { view: 'groups', group_by: ['asn', 'planet', 'asn'], metric: 'nope', sort: 'random', range: '90d', country: 'germany', asn: 'AS0', type: 'smtp' },
      current,
    );
    expect(state.tab).toBe('groups');
    expect(state.scope).toEqual(EMPTY_SCOPE);
    expect(state.groups).toEqual({ dims: ['asn'], metrics: DEFAULT_GROUPS.metrics, sort: '-measurements', range: '24h' });
    expect(state.series).toEqual(current.series);
    expect(fromViewQuery({}, current).tab).toBe('series');
  });

  it('reads a scope from links into Explore', () => {
    expect(readScope({ country: 'de', asn: 'AS3320', ip_version: '4', type: 'ping', target: 'example' })).toEqual({
      country: 'DE',
      asn: 3320,
      target: 'example',
      ipVersion: 4,
      type: 'ping',
    });
  });
});

// @vitest-environment node

import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import type { CommunityEvent } from '../types-community';
import { demoClient } from './testkit';

// The demo follows the catalog of the backend. Reading its source keeps them from drifting.
const source = readFileSync(
  fileURLToPath(new URL('../../../../backend/internal/community/achievements.go', import.meta.url)),
  'utf8',
);
const backend = [
  ...source.matchAll(/^\s*\{Key: "([a-z0-9_]+)", Category: "([a-z_]+)", Name: "([^"]+)",(.*)$/gm),
].map(([, key, category, name, rest = '']) => ({
  key,
  category,
  name,
  grades: Number(/Grades: (\d)/.exec(rest)?.[1]),
  limited: rest.includes('Limited: true'),
  unit: /Unit: "([a-z]+)"/.exec(rest)?.[1] ?? null,
}));

const PARAMS: Record<CommunityEvent['kind'], string[]> = {
  network_milestone: ['nodes'],
  country_first: ['country'],
  need_closed: ['reason_code', 'scope_type', 'country'],
  achievement: ['key', 'grade'],
};

describe('distinctions of the demo', () => {
  const client = demoClient(42);

  it('have the catalog of the backend', async () => {
    expect(backend).toHaveLength(12);
    const catalog = (await client.public.community.achievements()).data;
    expect(
      catalog.map(({ key, category, name, grades, limited }) => ({
        key,
        category,
        name,
        grades,
        limited,
      })),
    ).toEqual(
      backend.map(({ key, category, name, grades, limited }) => ({
        key,
        category,
        name,
        grades,
        limited,
      })),
    );
  });

  it('report progress in the units of the backend', async () => {
    const { progress, achievements } = (await client.public.contributor.dashboard()).data;
    expect(progress.length).toBeGreaterThan(0);
    for (const entry of progress) {
      const definition = backend.find((item) => item.key === entry.key);
      expect(definition?.grades, entry.key).toBeGreaterThan(1);
      expect(entry.unit).toBe(definition?.unit);
      expect(entry.next_grade).toBeLessThanOrEqual(definition?.grades ?? 0);
      expect(entry.current).toBeLessThan(entry.target);
    }
    const keys = new Set(backend.map((item) => item.key));
    for (const award of achievements) {
      expect(keys.has(award.key), award.key).toBe(true);
      const grades = backend.find((item) => item.key === award.key)?.grades ?? 0;
      expect(
        grades > 1 ? award.grade >= 1 && award.grade <= grades : award.grade === 0,
        award.key,
      ).toBe(true);
    }
  });

  it('fill the feed in the form of the backend', async () => {
    const { feed } = (await client.public.community.overview()).data;
    expect(feed.length).toBeGreaterThan(0);
    expect(feed.length).toBeLessThanOrEqual(20);
    expect(new Set(feed.map((event) => event.kind)).size).toBeGreaterThanOrEqual(3);
    for (const event of feed) {
      expect(event.message_key).toBe(`community.event.${event.kind}`);
      for (const param of PARAMS[event.kind])
        expect(event.params, `${event.kind} ${param}`).toHaveProperty(param);
      expect(Object.keys(event.params).some((key) => key.startsWith('_'))).toBe(false);
      if (event.kind === 'achievement') expect(event.handle).not.toBeNull();
      if (event.kind === 'network_milestone') expect(event.handle).toBeNull();
    }
  });

  it('show the place of an award only as far as the profile allows', async () => {
    const board = (await client.public.community.leaderboard({ limit: 100 })).data;
    for (const entry of board.entries.slice(0, 30)) {
      const profile = (await client.public.community.contributor(entry.handle)).data;
      for (const award of profile.achievements) {
        if (profile.countries === null)
          expect(award.context, entry.handle).not.toHaveProperty('country');
        if (profile.networks === null)
          expect(award.context, entry.handle).not.toHaveProperty('asn');
      }
    }
  });
});

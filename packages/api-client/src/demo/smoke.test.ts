import { createApiClient } from '../client';
import { derive } from './aggregates';
import { isOpenNeed } from './community';
import { createDemoTransport } from './index';
import { getWorld } from './world';

const NOW = Date.UTC(2026, 11, 4, 10, 30, 0);

describe('smoke', () => {
  it('prints the size of the world', async () => {
    const world = getWorld(1, NOW);
    const derived = derive(world);
    console.log(
      JSON.stringify(
        {
          buildMs: world.buildMs,
          nodes: world.nodes.length,
          status: derived.status,
          networks: world.networks.length,
          asnsOnline: derived.asnsOnline,
          countries: derived.countriesCovered,
          cells: derived.cells.length,
          anchors: derived.anchors,
          platform: derived.platform,
          community: derived.community,
          targets: world.targets.length,
          incidents: world.incidents.length,
          contributors: world.community.contributors.length,
          needs: world.community.needs.length,
          openNeeds: world.community.needs.filter(isOpenNeed).length,
          outage: { name: world.outage.network.name, affected: world.outage.affected.length, total: world.outage.total },
          me: world.community.me.score.score,
          meNodes: world.community.me.nodes.map((index) => world.nodes[index]?.name),
          meAwards: world.community.me.achievements.map((award) => `${award.key}:${award.grade}`),
          coverageLevels: derived.countries.reduce<Record<string, number>>((acc, country) => {
            acc[country.coverage_level] = (acc[country.coverage_level] ?? 0) + 1;
            return acc;
          }, {}),
        },
        null,
        1,
      ),
    );
    const client = createApiClient(createDemoTransport({ seed: 1, now: () => NOW, getCookie: () => '' }));
    const overview = await client.public.overview();
    console.log(JSON.stringify(overview.data.observed), JSON.stringify(overview.data.stats));
    const community = await client.public.community.overview();
    console.log(JSON.stringify(community.data.totals), JSON.stringify(community.data.feed.slice(0, 4)));
    const board = await client.public.community.leaderboard();
    console.log(board.data.contributors_listed, board.data.contributors_unlisted, JSON.stringify(board.data.entries[0]));
    const needs = await client.public.community.needs.list({ limit: 200 });
    const count = (key: 'level' | 'reason_code' | 'scope_type') =>
      needs.data.reduce<Record<string, number>>((acc, need) => {
        acc[need[key]] = (acc[need[key]] ?? 0) + 1;
        return acc;
      }, {});
    console.log(JSON.stringify([count('level'), count('reason_code'), count('scope_type')]));
    expect(world.nodes.length).toBe(5000);
  });
});

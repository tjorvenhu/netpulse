/**
 * Contributors, scores, distinctions and coverage needs of the demo world. Every person here is
 * invented: handles from a word list, addresses at example.org.
 */

import type { AdminNode, NetworkType } from '../types';
import type {
  AchievementDefinition,
  CommunitySettings,
  ContributionScore,
  CoverageNeed,
  ScoreComponent,
} from '../types-community';
import {
  achievementRules,
  communityFacts,
  definitionOf,
  evaluateAchievements,
  type CommunityFacts,
} from './achievements';
import { HANDLE_FIRST, HANDLE_SECOND } from './catalog';
import { DEMO_LOGIN_EMAIL } from './contract';
import { countryByCode, type GeoCountry } from './geo';
import type { CommunityWorld, DemoContributor, World } from './model';
import { clamp, DAY, HOUR, iso, MINUTE, rngFor, round, type Rng } from './rng';

export const CONTRIBUTOR_TOTAL = 300;
export const DEMO_HANDLE = 'quiet-beacon';

const FOUNDING_MAX = 100;
/** The early phase of the demo network ended this many days before the world day. */
const EARLY_ADOPTER_DAYS = 365;

/** Share of the last 30 days a node was online. A pure function of seed and node. */
export function nodeUptime(seed: number, node: AdminNode): number | null {
  const rng = rngFor(seed, 'uptime', node.id);
  switch (node.status) {
    case 'online':
    case 'maintenance':
    case 'updating':
      return round(1 - rng.next() ** 3 * 0.03, 4);
    case 'degraded':
    case 'quarantined':
      return round(rng.float(0.9, 0.975), 4);
    case 'offline':
      return round(rng.float(0.3, 0.92), 4);
    case 'pending':
      return null;
    default:
      return 0;
  }
}

// ---------------------------------------------------------------------------
// Catalog of distinctions
// ---------------------------------------------------------------------------

export function achievementCatalog(community: CommunityWorld): (AchievementDefinition & { holders: number })[] {
  const eligible = community.contributors.filter((contributor) => contributor.score.eligible);
  return achievementRules(community.settings).map((rule) => {
    const holders = eligible.filter((contributor) =>
      contributor.achievements.some((award) => award.key === rule.key),
    ).length;
    return {
      ...definitionOf(rule),
      held_by_share: eligible.length >= 20 ? round(holders / eligible.length, 4) : null,
      holders,
    };
  });
}

// ---------------------------------------------------------------------------
// Contributors
// ---------------------------------------------------------------------------

const BIOS = [
  'Runs nodes at home and in a small colocation rack.',
  'Network engineer. Measures from two fiber lines and one LTE router.',
  'Hosts a node at a university lab.',
  'Raspberry Pi behind a cable modem, online since the first week.',
  'Operates a regional wireless network and shares its view.',
  'Homelab with dual-stack fiber.',
];

interface Census {
  perCountry: Map<string, number>;
  perAsn: Map<number, number>;
  facts: CommunityFacts;
}

function census(world: World, contributors: DemoContributor[], needs: CoverageNeed[]): Census {
  const perCountry = new Map<string, number>();
  const perAsn = new Map<number, number>();
  for (const node of world.nodes) {
    if (node.status === 'revoked' || node.status === 'retired') continue;
    if (node.country) perCountry.set(node.country, (perCountry.get(node.country) ?? 0) + 1);
    if (node.asn !== null) perAsn.set(node.asn, (perAsn.get(node.asn) ?? 0) + 1);
  }
  const met = needs.filter((need) => !isOpenNeed(need));
  return { perCountry, perAsn, facts: communityFacts(world, contributors, met) };
}

/** Firsts, closed needs and milestones of the current world, for the feed. */
export function currentFacts(world: World): CommunityFacts {
  const met = world.community.needs.filter((need) => !isOpenNeed(need));
  return communityFacts(world, world.community.contributors, met);
}

function ownNodes(world: World, contributor: DemoContributor): AdminNode[] {
  return contributor.nodes.flatMap((index) => world.nodes[index] ?? []);
}

/** Recomputes score, uptime and distinctions of one contributor from the nodes it owns. */
function evaluateContributor(
  world: World,
  contributor: DemoContributor,
  counts: Census,
  settings: CommunitySettings,
): void {
  const nodes = ownNodes(world, contributor);
  const minNodeAge = settings.min_node_age_days;
  const minAccountAge = settings.min_account_age_days;
  const ageDays = (node: AdminNode) => (world.dayStart - Date.parse(node.registered_at)) / DAY;
  const counted = nodes.filter(
    (node) =>
      (node.status === 'online' || node.status === 'degraded' || node.status === 'maintenance') &&
      ageDays(node) >= minNodeAge,
  );
  const uptimes = nodes.flatMap((node) => nodeUptime(world.seed, node) ?? []);
  const uptime = uptimes.length > 0 ? uptimes.reduce((a, b) => a + b, 0) / uptimes.length : null;
  const reliable = nodes.filter((node) => (nodeUptime(world.seed, node) ?? 0) > 0.99).length;
  const trusted = nodes.filter((node) => node.trust_score >= 70).length;
  const meanTrust = nodes.length > 0 ? nodes.reduce((sum, node) => sum + node.trust_score, 0) / nodes.length : 0;
  const countries = [...new Set(counted.flatMap((node) => node.country ?? []))];
  const asns = [...new Set(counted.flatMap((node) => node.asn ?? []))];
  const rareCountries = countries.filter((code) => (counts.perCountry.get(code) ?? 0) < 10);
  const rareAsns = asns.filter((asn) => (counts.perAsn.get(asn) ?? 0) < 3);
  const perspectives = new Set(counted.map((node) => `${node.asn}:${node.city}`)).size;
  const oldest = nodes.reduce((max, node) => Math.max(max, ageDays(node)), 0);
  const days = Math.max(0, Math.min(contributor.joinedDaysAgo, Math.round(oldest)));

  const rarity =
    countries.length > 0
      ? countries.reduce((sum, code) => sum + 1 / (1 + (counts.perCountry.get(code) ?? 0) / 20), 0) / countries.length
      : 0;
  const values: Record<ScoreComponent['key'], number> = {
    reliability: uptime === null ? 0 : clamp((uptime - 0.9) / 0.1, 0, 1),
    data_quality: clamp(meanTrust / 100, 0, 1),
    coverage: counted.length === 0 ? 0 : clamp(rarity * 1.1 + 0.1 * (countries.length - 1), 0, 1),
    network_diversity:
      counted.length === 0 ? 0 : clamp(0.2 + 0.12 * (asns.length - 1) + 0.45 * (rareAsns.length / Math.max(1, asns.length)), 0, 1),
    longevity: clamp(days / 365, 0, 1),
  };
  const component = (key: ScoreComponent['key'], label: string, max: number, explanation: string): ScoreComponent => ({
    key,
    label,
    value: round(values[key], 3),
    points: Math.round(values[key] * max),
    max_points: max,
    explanation,
  });
  const plural = (count: number, one: string, many = `${one}s`) => `${count} ${count === 1 ? one : many}`;
  const single = nodes.length === 1;
  const components: ScoreComponent[] = [
    component(
      'reliability',
      'Reliability',
      300,
      single
        ? `The node was online ${reliable === 1 ? 'more' : 'less'} than 99 % of the last 30 days.`
        : `${reliable} of ${nodes.length} nodes were online more than 99 % of the last 30 days.`,
    ),
    component(
      'data_quality',
      'Data quality',
      250,
      single
        ? `The node ${trusted === 1 ? 'passed every plausibility check' : 'failed plausibility checks'} in the last 30 days.`
        : `${trusted} of ${nodes.length} nodes passed every plausibility check of the last 30 days.`,
    ),
    component(
      'coverage',
      'Coverage',
      200,
      countries.length === 0
        ? 'No node counts toward coverage yet.'
        : `Nodes in ${plural(countries.length, 'country', 'countries')}. ${rareCountries.length} of them have fewer than 10 nodes in the whole network.`,
    ),
    component(
      'network_diversity',
      'Network diversity',
      150,
      asns.length === 0
        ? 'No node counts toward network diversity yet.'
        : `Nodes in ${plural(asns.length, 'network')}. ${rareAsns.length} of them have fewer than 3 nodes in the whole network.`,
    ),
    component('longevity', 'Longevity', 100, `The oldest node has reported for ${plural(days, 'day')}. The full value is reached after 365 days.`),
  ];

  let reason: string | null = null;
  if (contributor.joinedDaysAgo < minAccountAge) reason = `The account is younger than ${minAccountAge} days.`;
  else if (counted.length === 0) reason = `No node has been validated for ${minNodeAge} days yet.`;
  const score: ContributionScore = {
    score: components.reduce((sum, entry) => sum + entry.points, 0),
    eligible: reason === null,
    not_eligible_reason: reason,
    components,
    perspectives,
    nodes_counted: counted.length,
    nodes_total: nodes.length,
    computed_at: iso(world.dayStart - 10 * MINUTE),
  };
  contributor.score = score;
  contributor.uptime_30d = uptime === null ? null : round(uptime, 4);
  contributor.coveragePoints = components.find((entry) => entry.key === 'coverage')?.points ?? 0;

  // Distinctions follow from the same facts.
  const evaluation = evaluateAchievements({
    world,
    contributor,
    counted,
    facts: counts.facts,
    settings,
    uptime: (node) => nodeUptime(world.seed, node),
  });
  contributor.achievements = evaluation.awards;
  contributor.awardNodes = evaluation.awardNodes;
  contributor.achievementValues = evaluation.values;
}

/** Measurements of all own nodes since they were registered, estimated from the current rate. */
export function contributorMeasurements(world: World, contributor: DemoContributor): number {
  let total = 0;
  for (const index of contributor.nodes) {
    const node = world.nodes[index];
    const clock = world.clocks[index];
    if (!node || !clock) continue;
    const days = Math.max(0, (world.dayStart - Date.parse(node.registered_at)) / DAY);
    total += (clock.live.measurements_per_min ?? 0) * 1440 * days * (nodeUptime(world.seed, node) ?? 0);
  }
  return Math.round(total);
}

export function rankContributors(community: CommunityWorld): void {
  const listed = community.contributors
    .filter(isListed)
    .sort((a, b) => b.score.score - a.score.score || (a.profile.handle < b.profile.handle ? -1 : 1));
  community.rankOverall = new Map(listed.map((contributor, index) => [contributor.user_id, index + 1]));
}

export function isListed(contributor: DemoContributor): boolean {
  return (
    contributor.profile.is_public &&
    contributor.profile.on_leaderboard &&
    !contributor.profile.hidden_by_admin &&
    !contributor.excluded &&
    contributor.score.eligible
  );
}

function emptyScore(): ContributionScore {
  return {
    score: 0,
    eligible: false,
    not_eligible_reason: null,
    components: [],
    perspectives: 0,
    nodes_counted: 0,
    nodes_total: 0,
    computed_at: iso(0),
  };
}

const NODE_COUNTS: [min: number, max: number, weight: number][] = [
  [1, 1, 40],
  [2, 2, 20],
  [3, 3, 12],
  [4, 8, 12],
  [9, 20, 10],
  [21, 60, 6],
];

function buildContributors(world: World, rng: Rng): DemoContributor[] {
  const handles = new Set<string>([DEMO_HANDLE]);
  const contributors: DemoContributor[] = [];
  for (let i = 0; i < CONTRIBUTOR_TOTAL; i += 1) {
    const member = i + 1;
    const isMe = member === 87;
    let handle = DEMO_HANDLE;
    if (!isMe) {
      handle = `${rng.pick(HANDLE_FIRST)}-${rng.pick(HANDLE_SECOND)}`;
      while (handles.has(handle)) handle = `${handle.replace(/-\d+$/, '')}-${rng.int(2, 99)}`;
      handles.add(handle);
    }
    const joinedDaysAgo = isMe ? 240 : Math.max(2, Math.round(700 * (1 - i / CONTRIBUTOR_TOTAL) ** 1.3 + rng.float(-6, 6)));
    const isPublic = isMe ? true : rng.chance(0.72);
    const title = handle
      .split('-')
      .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
      .join(' ');
    contributors.push({
      user_id: rng.uuid(),
      email: isMe ? DEMO_LOGIN_EMAIL : `${handle}@example.org`,
      profile: {
        handle,
        display_name: isMe || rng.chance(0.6) ? title : handle,
        bio: isMe ? 'Two lines at home, one rack unit in Amsterdam and one node in Ulaanbaatar.' : rng.chance(0.4) ? rng.pick(BIOS) : '',
        website: !isMe && rng.chance(0.2) ? `https://${handle}.example` : '',
        is_public: isPublic,
        on_leaderboard: isMe ? true : isPublic && rng.chance(0.85),
        show_countries: isMe ? true : rng.chance(0.7),
        show_networks: isMe ? true : rng.chance(0.5),
        show_since: isMe ? true : rng.chance(0.8),
        member_number: member,
        hidden_by_admin: false,
        handle_change_allowed_at: null,
      },
      joinedDaysAgo,
      joined_at: iso(world.dayStart - joinedDaysAgo * DAY - rng.int(0, 86_399) * 1000),
      nodes: [],
      score: emptyScore(),
      uptime_30d: null,
      coveragePoints: 0,
      achievements: [],
      awardNodes: new Map(),
      achievementValues: new Map(),
      flags: [],
      excluded: false,
    });
  }
  return contributors;
}

/** Hands the community nodes to the contributors. Small holdings stay in one place. */
function assignNodes(world: World, rng: Rng, contributors: DemoContributor[], me: DemoContributor): number[] {
  const reserved = new Set(world.demoNodeIds);
  const pool: number[] = [];
  const pending: number[] = [];
  world.nodes.forEach((node, index) => {
    if (node.ownership !== 'community') return;
    if (reserved.has(node.id)) me.nodes.push(index);
    else if (node.status === 'pending' && pending.length < 5) pending.push(index);
    else pool.push(index);
  });

  // Runs of up to four neighbours (same country and place) stay together, the runs are shuffled.
  const runs: number[][] = [];
  for (let at = 0; at < pool.length; ) {
    const length = rng.int(1, 4);
    runs.push(pool.slice(at, at + length));
    at += length;
  }
  const shuffled = runs
    .map((run) => ({ run, order: rng.next() }))
    .sort((a, b) => a.order - b.order)
    .flatMap((entry) => entry.run);

  const others = contributors.filter((contributor) => contributor !== me);
  const wishes = others.map(() => {
    const [min, max] = rng.weighted(NODE_COUNTS, (entry) => entry[2]);
    return rng.int(min, max);
  });
  const wished = wishes.reduce((a, b) => a + b, 0);
  let at = 0;
  let given = 0;
  others.forEach((contributor, index) => {
    const share = ((wishes[index] ?? 1) / wished) * shuffled.length;
    const count = Math.max(1, Math.min(Math.round(given + share) - at, shuffled.length - at - (others.length - index - 1)));
    contributor.nodes = shuffled.slice(at, at + count);
    at += count;
    given += share;
  });
  const last = others[others.length - 1];
  if (last && at < shuffled.length) last.nodes.push(...shuffled.slice(at));

  for (const contributor of contributors) {
    for (const index of contributor.nodes) {
      const node = world.nodes[index];
      if (node) node.owner = { id: contributor.user_id, label: contributor.profile.handle };
    }
  }
  return pending;
}

// ---------------------------------------------------------------------------
// Coverage needs
// ---------------------------------------------------------------------------

type Level = CoverageNeed['level'];

const PRIORITY: Record<Level, [number, number]> = {
  critical: [86, 100],
  high: [66, 85],
  medium: [40, 65],
  low: [10, 39],
};

function buildNeeds(world: World, rng: Rng): CoverageNeed[] {
  const stats = new Map<string, { nodes: number; asns: Set<number>; types: Set<NetworkType>; v6: number }>();
  for (const node of world.nodes) {
    if (!node.country || (node.status !== 'online' && node.status !== 'degraded')) continue;
    const entry = stats.get(node.country) ?? { nodes: 0, asns: new Set<number>(), types: new Set<NetworkType>(), v6: 0 };
    entry.nodes += 1;
    if (node.asn !== null) entry.asns.add(node.asn);
    entry.types.add(node.network_type);
    if (node.has_ipv6) entry.v6 += 1;
    stats.set(node.country, entry);
  }
  const needs: CoverageNeed[] = [];
  const add = (
    country: GeoCountry | undefined,
    scope: CoverageNeed['scope_type'],
    reason: CoverageNeed['reason_code'],
    level: Level,
    current: number,
    wanted: number,
    extra: Partial<CoverageNeed> = {},
  ) => {
    const [low, high] = PRIORITY[level];
    needs.push({
      id: `need-${rng.hex(10)}`,
      scope_type: scope,
      country: country?.code ?? null,
      region_name: '',
      asn: null,
      as_name: '',
      network_type: '',
      level,
      priority: rng.int(low, high),
      reason_code: reason,
      nodes_current: current,
      nodes_wanted: wanted,
      pledges: rng.weighted([0, 1, 2, 3], (entry) => [55, 28, 12, 5][entry] ?? 1),
      lat: country?.lat ?? null,
      lon: country?.lon ?? null,
      ...extra,
    });
  };

  const empty = world.countries.filter((country) => country.weight === 0);
  const large = new Set(['CD', 'SD', 'MM', 'IQ', 'AF', 'UZ', 'AO', 'YE']);
  empty
    .map((country) => ({ country, order: rng.next() - (large.has(country.code) ? 1 : 0) }))
    .sort((a, b) => a.order - b.order)
    .slice(0, 9)
    .forEach(({ country }) => add(country, 'country', 'no_nodes', large.has(country.code) ? 'critical' : 'high', 0, large.has(country.code) ? 5 : 3));

  const covered = world.countries.filter((country) => country.weight > 0);
  const view = (country: GeoCountry) => stats.get(country.code) ?? { nodes: 0, asns: new Set<number>(), types: new Set<NetworkType>(), v6: 0 };
  covered
    .filter((country) => view(country).nodes > 0 && view(country).nodes <= 4)
    .slice(0, 8)
    .forEach((country) => add(country, 'country', 'too_few_nodes', view(country).nodes <= 2 ? 'high' : 'medium', view(country).nodes, 6));
  covered
    .filter((country) => view(country).nodes >= 2 && view(country).asns.size === 1)
    .slice(0, 4)
    .forEach((country) => add(country, 'country', 'single_network', 'medium', view(country).nodes, view(country).nodes + 3));
  covered
    .filter((country) => view(country).nodes >= 3 && !view(country).types.has('RES'))
    .slice(0, 4)
    .forEach((country) => add(country, 'access_type', 'no_residential', 'medium', 0, 3, { network_type: 'RES' }));
  covered
    .filter((country) => view(country).nodes >= 5 && !view(country).types.has('MOB'))
    .slice(0, 4)
    .forEach((country) => add(country, 'access_type', 'no_mobile', 'low', 0, 2, { network_type: 'MOB' }));
  covered
    .filter((country) => view(country).nodes >= 2 && view(country).v6 <= 1)
    .slice(0, 4)
    .forEach((country) => add(country, 'ipv6', 'no_ipv6', view(country).v6 === 0 ? 'medium' : 'low', view(country).v6, 3));
  for (const network of world.missingNetworks) {
    add(countryByCode(network.country), 'asn', 'major_network_missing', 'high', 0, 3, {
      asn: network.asn,
      as_name: network.name,
      network_type: network.network_type,
    });
  }
  // Second cities of large countries, where the nodes sit in the first city.
  const perRegion = new Map<string, number>();
  for (const node of world.nodes) {
    if (node.status === 'online') perRegion.set(node.region_code, (perRegion.get(node.region_code) ?? 0) + 1);
  }
  covered
    .flatMap((country) => country.locations.slice(1).map((location) => ({ country, location })))
    .map((entry) => ({ ...entry, nodes: perRegion.get(`${entry.country.code}-${entry.location.code}`) ?? 0 }))
    .sort((a, b) => a.nodes - b.nodes || (a.location.code < b.location.code ? -1 : 1))
    .slice(0, 4)
    .forEach(({ country, location, nodes }) =>
      add(country, 'region', 'too_few_nodes', 'low', nodes, nodes + 4, { region_name: location.city, lat: location.lat, lon: location.lon }),
    );

  // Needs that are met stay in the list of the operations center.
  const mongolia = countryByCode('MN');
  if (mongolia) add(mongolia, 'country', 'no_nodes', 'high', 1, 1, { pledges: 1 });
  covered
    .filter((country) => view(country).nodes >= 6 && view(country).nodes <= 14)
    .slice(0, 9)
    .forEach((country) => add(country, 'country', 'too_few_nodes', 'medium', view(country).nodes, 6));

  return needs.sort((a, b) => b.priority - a.priority || (a.id < b.id ? -1 : 1));
}

export function isOpenNeed(need: CoverageNeed): boolean {
  return need.nodes_current < need.nodes_wanted;
}

// ---------------------------------------------------------------------------
// Build
// ---------------------------------------------------------------------------

export function recomputeCommunity(world: World): void {
  const { community } = world;
  const counts = census(world, community.contributors, community.needs);
  for (const contributor of community.contributors) evaluateContributor(world, contributor, counts, community.settings);
  rankContributors(community);
}

export function buildCommunity(world: World): CommunityWorld {
  const rng = rngFor(world.seed, 'community');
  const contributors = buildContributors(world, rng);
  const me = contributors.find((contributor) => contributor.profile.handle === DEMO_HANDLE);
  if (!me) throw new Error('the demo world has no demo contributor');
  const claimable = assignNodes(world, rng, contributors, me);
  // The needs come first: a met need is a closed need, and closed needs count for distinctions.
  const needs = buildNeeds(world, rng);
  const settings: CommunitySettings = {
    leaderboard_enabled: true,
    public_profiles_enabled: true,
    founding_until: null,
    founding_max_number: FOUNDING_MAX,
    early_adopter_until: iso(world.dayStart - EARLY_ADOPTER_DAYS * DAY),
    min_node_age_days: 7,
    min_account_age_days: 14,
    handle_change_interval_days: 30,
  };
  const counts = census(world, contributors, needs);
  for (const contributor of contributors) evaluateContributor(world, contributor, counts, settings);

  // A few accounts an operator should look at.
  const big = contributors.filter((contributor) => contributor !== me && contributor.nodes.length >= 6);
  const flagged = (index: number) => big[(index * 7 + 3) % Math.max(1, big.length)];
  const cluster = flagged(0);
  if (cluster) {
    cluster.flags.push({ code: 'same_prefix_cluster', text: `${Math.max(4, cluster.nodes.length - 2)} of ${cluster.nodes.length} nodes report from the same /24.` });
  }
  const synced = flagged(1);
  if (synced) {
    synced.flags.push({ code: 'synchronized_enrollment', text: `${Math.min(6, synced.nodes.length)} nodes were enrolled within 4 minutes.` });
    synced.excluded = true;
  }
  const jump = flagged(2);
  if (jump) jump.flags.push({ code: 'score_jump', text: 'The score rose by 180 points within 24 hours.' });
  const both = flagged(3);
  if (both) {
    both.flags.push(
      { code: 'same_prefix_cluster', text: `${Math.max(4, both.nodes.length - 1)} of ${both.nodes.length} nodes report from the same /24.` },
      { code: 'result_mismatch', text: 'Results of 3 nodes differ from 8 other nodes in the same network.' },
    );
    both.profile.hidden_by_admin = true;
  }
  const hidden = contributors[211];
  if (hidden && hidden !== me) hidden.profile.hidden_by_admin = true;

  const open = needs.filter(isOpenNeed);
  const pledges: CommunityWorld['pledges'] = new Map();
  const pledgeTargets = [open.find((need) => need.reason_code === 'no_mobile'), open.find((need) => need.scope_type === 'region')];
  pledgeTargets.forEach((need, index) => {
    if (!need) return;
    need.pledges += 1;
    pledges.set(need.id, { created_at: iso(world.dayStart - (9 + index * 14) * DAY - 3 * HOUR), status: 'open' });
  });

  const community: CommunityWorld = {
    contributors,
    byHandle: new Map(contributors.map((contributor) => [contributor.profile.handle, contributor])),
    byUserId: new Map(contributors.map((contributor) => [contributor.user_id, contributor])),
    me,
    profileRemoved: false,
    needs,
    needById: new Map(needs.map((need) => [need.id, need])),
    pledges,
    settings,
    rankOverall: new Map(),
    claimable,
    nodeSettings: new Map(),
  };
  rankContributors(community);
  return community;
}

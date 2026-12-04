/** Handlers of the community API: public, signed in (/me/contributor) and operations center. */

import type { AdminNode, MeasurementType, NetworkType, Series } from '../types';
import type {
  AchievementAward,
  AchievementDefinition,
  AdminContributor,
  CommunityEvent,
  CommunityOverview,
  CommunitySettings,
  ContributorDashboard,
  ContributorNode,
  ContributorProfileSettings,
  CoverageCountry,
  CoverageMap,
  CoverageNeed,
  Leaderboard,
  LeaderboardBoard,
  LeaderboardEntry,
  LeaderboardPeriod,
  NeedLevel,
  ProfileExposure,
  PublicContributor,
} from '../types-community';
import { achievementProgress, achievementRules, orderAwards, publicContext } from './achievements';
import { derive } from './aggregates';
import { AGENT_VERSIONS } from './catalog';
import {
  achievementCatalog,
  contributorMeasurements,
  currentFacts,
  isListed,
  isOpenNeed,
  nodeUptime,
  rankContributors,
  recomputeCommunity,
} from './community';
import { countryByCode, countryName, distanceKm } from './geo';
import { bodyObject, conflict, invalid, notFound, param, problem, stringField, validation, type Ctx, type Reply } from './http';
import { listReply, oneOf, type ListSpec } from './lists';
import type { DemoContributor, World } from './model';
import { nameProblem } from './names';
import { isMember, operators } from './privacy';
import { emptyLive, nextId, touch } from './world';
import { DAY, iso, MINUTE, rngFor, round } from './rng';
import { dailySeries } from './timeseries';

// ---------------------------------------------------------------------------
// Shared
// ---------------------------------------------------------------------------

function ownNodes(world: World, contributor: DemoContributor): AdminNode[] {
  return contributor.nodes.flatMap((index) => world.nodes[index] ?? []);
}

function isVisible(world: World, contributor: DemoContributor): boolean {
  const { community } = world;
  if (!community.settings.public_profiles_enabled) return false;
  if (contributor === community.me && community.profileRemoved) return false;
  return contributor.profile.is_public && !contributor.profile.hidden_by_admin;
}

function isHiddenNode(world: World, nodeId: string | undefined): boolean {
  return nodeId !== undefined && world.community.nodeSettings.get(nodeId)?.public_visibility === 'hidden';
}

/** The awards of a contributor as others see them: ordered, with the context its owner shows. */
function publicAwards(world: World, contributor: DemoContributor): AchievementAward[] {
  return orderAwards(contributor.achievements).map((award) => ({
    ...award,
    context: publicContext(award.context, contributor.profile, isHiddenNode(world, contributor.awardNodes.get(award.key))),
  }));
}

function withPledge(ctx: Ctx, need: CoverageNeed): CoverageNeed {
  if (!ctx.signedIn) return need;
  return { ...need, pledged_by_me: ctx.world.community.pledges.get(need.id)?.status === 'open' };
}

function places(nodes: AdminNode[]): { countries: string[]; asns: number[] } {
  const live = nodes.filter((node) => node.status !== 'retired' && node.status !== 'revoked');
  return {
    countries: [...new Set(live.flatMap((node) => node.country ?? []))].sort(),
    asns: [...new Set(live.flatMap((node) => node.asn ?? []))].sort((a, b) => a - b),
  };
}

// ---------------------------------------------------------------------------
// Public
// ---------------------------------------------------------------------------

/**
 * The public feed in the form of the backend (recompute.go, handlers_public.go): firsts in a
 * country, closed needs, awards of public profiles and milestones of validated community nodes.
 */
function communityFeed(world: World, now: number): CommunityEvent[] {
  const { community } = world;
  const facts = currentFacts(world);
  const rng = rngFor(world.seed, 'community-feed');
  const events: CommunityEvent[] = [];
  const push = (at: number, kind: CommunityEvent['kind'], params: CommunityEvent['params'], handle: string | null) => {
    if (at > now) return;
    events.push({ id: `cev-${rng.hex(10)}`, at: iso(at), kind, message_key: `community.event.${kind}`, params, handle });
  };
  // News about the network names its contributor only if the profile is public, shows countries
  // (and networks, for a need in a network) and the node is not hidden.
  const named = (owner: DemoContributor | null, nodeId: string, network: boolean): string | null => {
    if (!owner || !isVisible(world, owner) || isHiddenNode(world, nodeId)) return null;
    const { profile } = owner;
    if (!profile.show_countries || (network && !profile.show_networks)) return null;
    return profile.handle;
  };

  for (const first of facts.firsts) {
    if (first.kind !== 'country') continue;
    push(first.entry.at, 'country_first', { country: first.scope }, named(first.entry.owner, first.entry.node.id, false));
  }
  for (const closure of facts.closures) {
    const { need, entry } = closure;
    push(
      closure.at,
      'need_closed',
      { reason_code: need.reason_code, scope_type: need.scope_type, country: need.country ?? '' },
      named(entry.owner, entry.node.id, need.scope_type === 'asn'),
    );
  }
  // Every award of three hundred contributors would fill the feed. The demo keeps the newest
  // eight, so that firsts, closed needs and milestones stay in view.
  community.contributors
    .filter((contributor) => isVisible(world, contributor))
    .flatMap((contributor) => publicAwards(world, contributor).map((award) => ({ award, handle: contributor.profile.handle })))
    .filter(({ award }) => Date.parse(award.awarded_at) <= now)
    .sort((a, b) => (a.award.awarded_at < b.award.awarded_at ? 1 : a.award.awarded_at > b.award.awarded_at ? -1 : 0))
    .slice(0, 8)
    .forEach(({ award, handle }) => {
      push(Date.parse(award.awarded_at), 'achievement', { key: award.key, grade: award.grade, ...award.context }, handle);
    });
  for (const milestone of facts.milestones) push(milestone.at, 'network_milestone', { nodes: milestone.nodes }, null);

  return events
    .sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : a.id < b.id ? 1 : -1))
    .slice(0, 20);
}

export function communityOverview(ctx: Ctx): Reply<CommunityOverview> {
  const { world, now } = ctx;
  const { community } = world;
  const derived = derive(world);
  const countries = new Set<string>();
  const asns = new Set<number>();
  let perMin = 0;
  for (const node of world.nodes) {
    if (node.ownership !== 'community' || node.status !== 'online') continue;
    if (node.country) countries.add(node.country);
    if (node.asn !== null) asns.add(node.asn);
    perMin += node.live.measurements_per_min ?? 0;
  }
  const visible = community.contributors.filter((contributor) => isVisible(world, contributor));
  const recent = visible
    .flatMap((contributor) =>
      publicAwards(world, contributor).map((award) => ({
        handle: contributor.profile.handle,
        display_name: contributor.profile.display_name,
        award,
      })),
    )
    .filter((entry) => Date.parse(entry.award.awarded_at) <= now)
    .sort((a, b) => (a.award.awarded_at < b.award.awarded_at ? 1 : a.award.awarded_at > b.award.awarded_at ? -1 : 0))
    .slice(0, 10);

  const open = community.needs.filter(isOpenNeed);
  const feed = communityFeed(world, now);
  return {
    data: {
      totals: {
        contributors: community.contributors.filter((contributor) => contributor.score.nodes_counted > 0).length,
        public_profiles: visible.length,
        community_nodes_online: derived.communityOnline,
        countries: countries.size,
        asns: asns.size,
        measurements_30d: Math.round(perMin * 1440 * 30 * 0.97),
        community_share_of_nodes: derived.online > 0 ? round(derived.communityOnline / derived.online, 3) : null,
      },
      feed,
      recent_achievements: recent,
      open_needs: open.length,
      top_needs: open.slice(0, 6).map((need) => withPledge(ctx, need)),
    },
  };
}

const BOARDS: readonly LeaderboardBoard[] = ['overall', 'reliability', 'coverage', 'newcomers'];
const PERIODS: readonly LeaderboardPeriod[] = ['all', '30d'];

export function leaderboard(ctx: Ctx): Reply<Leaderboard> {
  const { world } = ctx;
  const { community } = world;
  if (!community.settings.leaderboard_enabled) {
    throw problem(404, 'disabled', 'Rankings are switched off', 'The operator of this platform switched rankings off.');
  }
  const board = (ctx.query.text('board') ?? 'overall') as LeaderboardBoard;
  const period = (ctx.query.text('period') ?? 'all') as LeaderboardPeriod;
  if (!BOARDS.includes(board)) throw invalid('board', `"${board}" is not a board. Use ${BOARDS.join(', ')}.`);
  if (!PERIODS.includes(period)) throw invalid('period', `"${period}" is not a period. Use all or 30d.`);
  const limit = Math.min(200, Math.max(1, Math.floor(ctx.query.number('limit') ?? 50)));

  const month = period === '30d';
  const recentShare = (contributor: DemoContributor) =>
    contributor.joinedDaysAgo <= 30 ? 1 : rngFor(world.seed, 'gain', contributor.user_id).float(0.02, 0.22);
  let listed = community.contributors.filter(
    (contributor) => isListed(contributor) && !(contributor === community.me && community.profileRemoved),
  );
  let basis = '';
  let unit: LeaderboardEntry['board_unit'] = 'points';
  let value: (contributor: DemoContributor) => number;
  switch (board) {
    case 'reliability':
      basis = 'Ordered by the mean uptime of all own nodes over the last 30 days.';
      unit = 'ratio';
      value = (contributor) => contributor.uptime_30d ?? 0;
      break;
    case 'coverage':
      basis = month
        ? 'Ordered by the coverage points gained in the last 30 days: nodes in countries and networks with few other nodes.'
        : 'Ordered by the coverage part of the score: nodes in countries and networks with few other nodes.';
      value = (contributor) => (month ? Math.round(contributor.coveragePoints * recentShare(contributor)) : contributor.coveragePoints);
      break;
    case 'newcomers': {
      const days = month ? 30 : 90;
      listed = listed.filter((contributor) => contributor.joinedDaysAgo <= days);
      basis = `Contributors whose account is at most ${days} days old, ordered by contribution score.`;
      value = (contributor) => contributor.score.score;
      break;
    }
    default:
      basis = month
        ? 'Ordered by the points gained in the last 30 days.'
        : 'Ordered by contribution score, highest first.';
      value = (contributor) => (month ? Math.round(contributor.score.score * recentShare(contributor)) : contributor.score.score);
  }
  const ordered = listed
    .map((contributor) => ({ contributor, value: value(contributor) }))
    .sort((a, b) => b.value - a.value || (a.contributor.profile.handle < b.contributor.profile.handle ? -1 : 1));
  const entries: LeaderboardEntry[] = ordered.slice(0, limit).map(({ contributor, value: boardValue }, index) => {
    const { countries, asns } = places(ownNodes(world, contributor));
    return {
      rank: index + 1,
      handle: contributor.profile.handle,
      display_name: contributor.profile.display_name,
      score: contributor.score.score,
      board_value: boardValue,
      board_unit: unit,
      perspectives: contributor.score.perspectives,
      countries_count: countries.length,
      networks_count: asns.length,
      top_achievements: publicAwards(world, contributor).slice(0, 3),
      member_number: contributor.profile.member_number,
    };
  });
  const active = community.contributors.filter((contributor) => contributor.score.nodes_total > 0).length;
  return {
    data: {
      board,
      period,
      basis,
      contributors_listed: ordered.length,
      contributors_unlisted: Math.max(0, active - community.rankOverall.size),
      entries,
      computed_at: iso(world.dayStart - 10 * MINUTE),
    },
  };
}

export function publicContributor(ctx: Ctx): Reply<PublicContributor> {
  const { world } = ctx;
  const contributor = world.community.byHandle.get(param(ctx, 'handle').toLowerCase());
  // One answer for unknown, private and hidden profiles, so the answer does not reveal which it is.
  if (!contributor || !isVisible(world, contributor)) throw notFound('There is no public profile with this handle.');
  const { profile } = contributor;
  const nodes = ownNodes(world, contributor).filter((node) => node.status !== 'retired' && node.status !== 'revoked');
  const { countries, asns } = places(nodes);
  const ranked = profile.on_leaderboard && isListed(contributor);
  const joined = new Date(Date.parse(contributor.joined_at));
  return {
    data: {
      handle: profile.handle,
      display_name: profile.display_name,
      bio: profile.bio,
      website: profile.website,
      member_number: profile.member_number,
      contributing_since: profile.show_since
        ? `${joined.getUTCFullYear()}-${String(joined.getUTCMonth() + 1).padStart(2, '0')}`
        : null,
      score: ranked ? contributor.score.score : null,
      rank_overall: ranked ? (world.community.rankOverall.get(contributor.user_id) ?? null) : null,
      nodes: nodes.length,
      perspectives: contributor.score.perspectives,
      uptime_30d: contributor.uptime_30d,
      countries: profile.show_countries ? countries : null,
      countries_count: countries.length,
      networks: profile.show_networks
        ? asns.map((asn) => ({ asn, name: world.networkByAsn.get(asn)?.name ?? `AS${asn}` }))
        : null,
      networks_count: asns.length,
      ipv6: nodes.some((node) => node.has_ipv6),
      achievements: publicAwards(world, contributor),
      components: ranked ? contributor.score.components : null,
    },
  };
}

export function achievements(ctx: Ctx): Reply<AchievementDefinition[]> {
  return {
    data: achievementCatalog(ctx.world.community).map(({ holders: _holders, ...definition }) => definition),
  };
}

const LEVEL_RANK: Record<NeedLevel, number> = { none: 0, low: 1, medium: 2, high: 3, critical: 4 };

export function coverageMap(ctx: Ctx): Reply<CoverageMap> {
  const { world } = ctx;
  const derived = derive(world);
  const open = world.community.needs.filter(isOpenNeed);
  const perCountry = new Map<string, { count: number; level: NeedLevel }>();
  for (const need of open) {
    if (!need.country) continue;
    const entry = perCountry.get(need.country) ?? { count: 0, level: 'none' as NeedLevel };
    entry.count += 1;
    if (LEVEL_RANK[need.level] > LEVEL_RANK[entry.level]) entry.level = need.level;
    perCountry.set(need.country, entry);
  }
  const countries: CoverageCountry[] = world.countries.map((country) => {
    const count = derived.perCountry.get(country.code);
    const need = perCountry.get(country.code);
    const online = count?.online ?? 0;
    return {
      code: country.code,
      name: country.name,
      continent: country.continent,
      nodes_online: online,
      asns: count?.asnsOnline.size ?? 0,
      network_types: count?.types ?? {},
      ipv6_nodes: count?.ipv6Online ?? 0,
      nodes_wanted: Math.max(online, country.weight === 0 ? 3 : 6),
      need_level: need?.level ?? 'none',
      open_needs: need?.count ?? 0,
    };
  });
  const withNodes = countries.filter((country) => country.nodes_online > 0).length;
  return {
    data: {
      summary: {
        countries_total: countries.length,
        countries_with_nodes: withNodes,
        countries_without_nodes: countries.length - withNodes,
        open_needs: open.length,
        critical_needs: open.filter((need) => need.level === 'critical').length,
        asns_observed: derived.asnsOnline,
      },
      countries,
      needs: open.slice(0, 50).map((need) => withPledge(ctx, need)),
      computed_at: iso(world.dayStart - 10 * MINUTE),
    },
    meta: { coverage: derived.coverage },
  };
}

const NEED_LIST: ListSpec<CoverageNeed> = {
  filters: {
    country: (item, values) => oneOf(item.country, values),
    scope_type: (item, values) => oneOf(item.scope_type, values),
    level: (item, values) => oneOf(item.level, values),
    reason_code: (item, values) => oneOf(item.reason_code, values),
  },
  search: (item) => [item.country, countryName(item.country), item.region_name, item.as_name, item.asn],
  sort: { level: (item) => LEVEL_RANK[item.level] },
  // The whitelist of the server (community publicNeedSorts). The node count is not in it: it is
  // withheld for small groups.
  sortable: ['priority', 'level', 'country', 'scope_type', 'nodes_wanted'],
  defaultSort: '-priority',
};

export function needs(ctx: Ctx): Reply<CoverageNeed[]> {
  const open = ctx.world.community.needs.filter(isOpenNeed).map((need) => withPledge(ctx, need));
  return listReply(open, ctx.query, NEED_LIST);
}

export function need(ctx: Ctx): Reply<CoverageNeed> {
  const found = ctx.world.community.needById.get(param(ctx, 'id'));
  if (!found) throw notFound('There is no coverage need with this id.');
  return { data: withPledge(ctx, found) };
}

// ---------------------------------------------------------------------------
// Signed in: /me/contributor
// ---------------------------------------------------------------------------

const ALL_TYPES: MeasurementType[] = ['ping', 'dns', 'http', 'tcp', 'tls', 'traceroute', 'ntp'];

export function contributorNode(world: World, index: number, earlier: AdminNode[]): ContributorNode | null {
  const node = world.nodes[index];
  const clock = world.clocks[index];
  if (!node || !clock) return null;
  const derived = derive(world);
  const settings = world.community.nodeSettings.get(node.id);
  const rng = rngFor(world.seed, 'contributor-node', node.id);
  const uptime = nodeUptime(world.seed, node);
  const perMin = node.live.measurements_per_min;
  const ageDays = (world.dayStart - Date.parse(node.registered_at)) / DAY;
  const minAge = world.community.settings.min_node_age_days;
  const latest = AGENT_VERSIONS[0]?.version ?? node.agent_version;
  const inCountry = derived.perCountry.get(node.country ?? '')?.nodes ?? 0;
  const inNetwork = node.asn === null ? 0 : (derived.perAsn.get(node.asn)?.nodes ?? 0);
  const noRawSockets = node.agent_runtime !== 'binary' && rng.chance(0.3);

  let reason: string | null = null;
  if (node.status === 'pending') reason = 'The node waits for approval.';
  else if (node.status === 'offline') reason = 'The node has not reported for more than 24 hours.';
  else if (node.status === 'quarantined') reason = 'The node is in quarantine.';
  else if (node.status === 'retired' || node.status === 'revoked') reason = 'The node is no longer part of the network.';
  else if (ageDays < minAge) reason = `The node counts after ${minAge} days of validated results.`;
  const duplicate = earlier.some((other) => other.asn === node.asn && other.city === node.city);

  const reasons: { code: string; text: string }[] = [];
  if (inCountry < 10) {
    reasons.push({ code: 'rare_country', text: `${inCountry} ${inCountry === 1 ? 'node reports' : 'nodes report'} from ${countryName(node.country)}.` });
  }
  if (inNetwork < 3) {
    reasons.push({ code: 'rare_network', text: `${inNetwork} ${inNetwork === 1 ? 'node reports' : 'nodes report'} from AS${node.asn}.` });
  }
  if (node.network_type === 'RES' || node.network_type === 'MOB') {
    reasons.push({ code: 'access_network', text: 'The node measures from an access network, where end users are.' });
  }
  const rarity = round(Math.min(1, 1 / (1 + inCountry / 20) + (inNetwork < 3 ? 0.25 : 0)), 2);

  return {
    id: node.id,
    name: node.name,
    display_name: node.display_name,
    status: node.status,
    status_reason: node.status_reason,
    trust_level: node.trust_level,
    trust_score: node.trust_score,
    paused: node.paused,
    public_visibility: settings?.public_visibility ?? 'aggregate',
    country: node.country,
    region_name: node.region_name,
    city: node.city,
    location_override: settings?.location_override ?? false,
    asn: node.asn,
    as_name: node.as_name,
    network_type: node.network_type,
    has_ipv4: node.has_ipv4,
    has_ipv6: node.has_ipv6,
    agent_version: node.agent_version,
    update_available: node.agent_version === latest ? null : latest,
    profile: node.profile,
    registered_at: node.registered_at,
    last_heartbeat_at: node.last_heartbeat_at,
    types: noRawSockets ? ALL_TYPES.filter((type) => type !== 'traceroute') : ALL_TYPES,
    missing_capabilities: noRawSockets ? { traceroute: 'Raw sockets are not available in this container.' } : {},
    stats: {
      uptime_30d: uptime,
      measurements_24h: perMin === null ? null : perMin * 1440,
      measurements_30d: clock.live.measurements_per_min === null || uptime === null ? null : Math.round(clock.live.measurements_per_min * 1440 * Math.min(30, ageDays) * uptime),
      success_rate_30d: node.live.error_rate === null ? null : round(1 - node.live.error_rate, 4),
      traffic_bytes_24h: node.live.traffic_bytes_day,
      traffic_bytes_30d: node.live.traffic_bytes_day === null ? null : Math.round(node.live.traffic_bytes_day * Math.min(30, ageDays)),
      cpu_percent: node.live.cpu_percent,
      memory_rss_mb: node.live.memory_rss_mb,
      assignments: node.live.assignments,
    },
    contribution: {
      counted: reason === null && !duplicate,
      not_counted_reason: reason ?? (duplicate ? 'Another node of yours already covers this network and place.' : null),
      rarity,
      rarity_reasons: reasons,
      is_representative: !duplicate,
    },
    local_limits: { max_requests_per_min: 60, max_bytes_per_day: 500_000_000, quiet_hours: null },
  };
}

function myNodes(world: World): ContributorNode[] {
  const earlier: AdminNode[] = [];
  const out: ContributorNode[] = [];
  for (const index of world.community.me.nodes) {
    const view = contributorNode(world, index, earlier);
    const node = world.nodes[index];
    if (view) out.push(view);
    if (node) earlier.push(node);
  }
  return out;
}

function findMyNode(ctx: Ctx): { index: number; node: AdminNode } {
  const { world } = ctx;
  const id = param(ctx, 'id');
  const index = world.community.me.nodes.find((entry) => world.nodes[entry]?.id === id);
  const node = index === undefined ? undefined : world.nodes[index];
  // Nodes of other owners answer like unknown nodes.
  if (index === undefined || !node) throw notFound('There is no node with this id in your account.');
  return { index, node };
}

function nodeHistory(ctx: Ctx, node: AdminNode, perMin: number | null): Series[] {
  const key = `contributor-node:${node.id}`;
  return [
    dailySeries(ctx.world, key, { key: 'measurements', label: 'Measurements per day', unit: 'count', base: (perMin ?? 0) * 1440, daily: 0, jitter: 0.04, effect: 0, min: 0, max: 1e9, digits: 0 }, 30, ctx.now),
    dailySeries(ctx.world, key, { key: 'uptime', label: 'Uptime per day', unit: 'percent', base: (nodeUptime(ctx.world.seed, node) ?? 0) * 100, daily: 0, jitter: 0.004, effect: 0, min: 0, max: 100, digits: 2 }, 30, ctx.now),
  ];
}

export function dashboard(ctx: Ctx): Reply<ContributorDashboard> {
  const { world, now } = ctx;
  const { community } = world;
  const me = community.me;
  const derived = derive(world);
  const nodes = ownNodes(world, me);
  const views = myNodes(world);
  const { countries, asns } = places(nodes);
  const online = nodes.filter((node) => node.status === 'online');
  const types: Partial<Record<NetworkType, number>> = {};
  for (const node of nodes) types[node.network_type] = (types[node.network_type] ?? 0) + 1;
  const perMin = nodes.reduce((sum, node) => sum + (node.live.measurements_per_min ?? 0), 0);
  const sum = (pick: (view: ContributorNode) => number | null): number | null => {
    const values = views.flatMap((view) => pick(view) ?? []);
    return values.length > 0 ? values.reduce((a, b) => a + b, 0) : null;
  };
  const success = views.flatMap((view) => view.stats.success_rate_30d ?? []);
  const total30 = sum((view) => view.stats.measurements_30d);

  const listed = community.contributors.filter(isListed);
  const position = (value: (contributor: DemoContributor) => number): number | null => {
    if (!isListed(me) || community.profileRemoved) return null;
    return listed.filter((other) => value(other) > value(me)).length + 1;
  };
  const totalMeasurements = contributorMeasurements(world, me);
  const progress = achievementProgress(achievementRules(community.settings), me.achievements, me.achievementValues);

  const home = nodes.find((node) => node.country === 'DE') ?? nodes[0];
  const open = community.needs.filter(isOpenNeed);
  const suggestions = open
    .filter((entry) => entry.lat !== null && entry.lon !== null && !community.pledges.has(entry.id))
    .map((entry) => ({
      entry,
      distance: home?.latitude != null && home.longitude != null ? distanceKm(home.latitude, home.longitude, entry.lat ?? 0, entry.lon ?? 0) : 0,
    }))
    .sort((a, b) => a.distance - b.distance || b.entry.priority - a.entry.priority)
    .slice(0, 5)
    .map(({ entry }) => withPledge(ctx, entry));

  const key = `contributor:${me.user_id}`;
  const history: Series[] = [
    dailySeries(world, key, { key: 'measurements', label: 'Measurements per day', unit: 'count', base: perMin * 1440, daily: 0, jitter: 0.03, effect: 0, min: 0, max: 1e9, digits: 0 }, 30, now),
    dailySeries(world, key, { key: 'uptime', label: 'Uptime per day', unit: 'percent', base: (me.uptime_30d ?? 0) * 100, daily: 0, jitter: 0.004, effect: 0, min: 0, max: 100, digits: 2 }, 30, now),
    dailySeries(world, key, { key: 'score', label: 'Score per day', unit: 'count', base: me.score.score, daily: 0, jitter: 0.008, effect: 0, min: 0, max: 1000, digits: 0 }, 30, now),
  ];

  return {
    data: {
      profile: community.profileRemoved ? null : me.profile,
      totals: {
        nodes_total: nodes.length,
        nodes_online: online.length,
        nodes_pending: nodes.filter((node) => node.status === 'pending').length,
        countries: countries.length,
        asns: asns.length,
        network_types: types,
        ipv6_nodes: nodes.filter((node) => node.has_ipv6).length,
        measurements_24h: nodes.length > 0 ? perMin * 1440 : null,
        measurements_30d: total30,
        measurements_total: nodes.length > 0 ? totalMeasurements : null,
        success_rate_30d: success.length > 0 ? round(success.reduce((a, b) => a + b, 0) / success.length, 4) : null,
        uptime_30d: me.uptime_30d,
        traffic_bytes_30d: sum((view) => view.stats.traffic_bytes_30d),
        network_share_30d: total30 === null || derived.perMin === 0 ? null : round(total30 / (derived.perMin * 1440 * 30), 6),
      },
      score: me.score,
      rank: me.score.eligible
        ? {
            overall: community.profileRemoved ? null : (community.rankOverall.get(me.user_id) ?? null),
            reliability: position((contributor) => contributor.uptime_30d ?? 0),
            coverage: position((contributor) => contributor.coveragePoints),
            of: listed.length,
          }
        : null,
      nodes: views,
      achievements: orderAwards(me.achievements),
      progress,
      impact: {
        only_node_in_countries: countries.filter((code) => {
          const mine = online.filter((node) => node.country === code).length;
          return mine > 0 && (derived.perCountry.get(code)?.online ?? 0) === mine;
        }),
        only_node_in_asns: asns
          .filter((asn) => {
            const mine = online.filter((node) => node.asn === asn).length;
            return mine > 0 && (derived.perAsn.get(asn)?.online ?? 0) === mine;
          })
          .map((asn) => ({ asn, name: world.networkByAsn.get(asn)?.name ?? `AS${asn}` })),
        needs_closed: community.needs.filter((entry) => !isOpenNeed(entry) && entry.country !== null && countries.includes(entry.country) && entry.nodes_wanted <= 1),
      },
      suggestions,
      pledges: [...community.pledges.entries()].flatMap(([id, pledge]) => {
        const entry = community.needById.get(id);
        return entry ? [{ need: withPledge(ctx, entry), created_at: pledge.created_at, status: pledge.status }] : [];
      }),
      history,
      exposure: exposure(world, me),
    },
  };
}

/** Countries and networks of the public nodes of a contributor in which nobody else runs a community node. */
function exposure(world: World, contributor: DemoContributor): ProfileExposure {
  const operatorOf = operators(world);
  const own = ownNodes(world, contributor).filter(
    (node) => node.status !== 'retired' && node.status !== 'revoked' && !isHiddenNode(world, node.id),
  );
  const mine = new Set(own.map((node) => operatorOf.get(node.id)));
  const others = new Set<string>();
  for (const node of world.nodes) {
    if (node.ownership === 'platform' || !isMember(node) || mine.has(operatorOf.get(node.id))) continue;
    if (node.country) others.add(`c:${node.country}`);
    if (node.asn !== null) others.add(`a:${node.asn}`);
  }
  const { countries, asns } = places(own);
  return {
    countries: countries.filter((code) => !others.has(`c:${code}`)),
    networks: asns
      .filter((asn) => !others.has(`a:${asn}`))
      .map((asn) => ({ asn, name: world.networkByAsn.get(asn)?.name ?? `AS${asn}` })),
  };
}

const RESERVED_HANDLES = new Set(['admin', 'administrator', 'netpulse', 'support', 'root', 'system', 'operator', 'staff']);

export function saveProfile(ctx: Ctx): Reply<ContributorProfileSettings> {
  const { community } = ctx.world;
  const me = community.me;
  const body = bodyObject(ctx);
  const handle = stringField(body, 'handle').toLowerCase();
  const displayName = stringField(body, 'display_name');
  const errors: { field: string; message: string; code?: string }[] = [];
  if (!/^[a-z0-9-]{3,30}$/.test(handle)) {
    errors.push({ field: 'handle', message: 'Use 3 to 30 characters: a to z, 0 to 9 and the hyphen.' });
  } else if (RESERVED_HANDLES.has(handle)) {
    errors.push({ field: 'handle', message: 'This handle is reserved.' });
  }
  const nameRefused =
    displayName !== '' && displayName !== me.profile.display_name
      ? nameProblem(displayName, 'display name', [...RESERVED_HANDLES])
      : null;
  if (displayName.length > 60) {
    errors.push({ field: 'display_name', message: 'Use at most 60 characters.' });
  } else if (nameRefused) {
    errors.push({ field: 'display_name', message: nameRefused.message, code: nameRefused.fieldCode });
  }
  if (stringField(body, 'bio').length > 280) errors.push({ field: 'bio', message: 'Use at most 280 characters.' });
  const website = stringField(body, 'website');
  if (website !== '' && !/^https:\/\/[^\s]+$/.test(website)) {
    errors.push({ field: 'website', message: 'Enter an address that starts with https://.' });
  }
  if (errors.length > 0) throw validation(errors);

  const changed = handle !== me.profile.handle;
  if (changed) {
    const owner = community.byHandle.get(handle);
    if (owner && owner !== me) throw conflict('This handle is taken.');
    const allowedAt = me.profile.handle_change_allowed_at;
    if (allowedAt && Date.parse(allowedAt) > ctx.now) {
      throw conflict(`The handle can be changed again on ${allowedAt.slice(0, 10)}.`);
    }
    community.byHandle.delete(me.profile.handle);
    community.byHandle.set(handle, me);
  }
  const flag = (field: keyof ContributorProfileSettings) =>
    typeof body[field] === 'boolean' ? (body[field] as boolean) : (me.profile[field] as boolean);
  me.profile = {
    ...me.profile,
    handle,
    display_name: displayName === '' ? handle : displayName,
    bio: stringField(body, 'bio'),
    website,
    is_public: flag('is_public'),
    on_leaderboard: flag('on_leaderboard'),
    show_countries: flag('show_countries'),
    show_networks: flag('show_networks'),
    show_since: flag('show_since'),
    handle_change_allowed_at: changed
      ? iso(ctx.now + community.settings.handle_change_interval_days * DAY)
      : me.profile.handle_change_allowed_at,
  };
  community.profileRemoved = false;
  for (const node of ownNodes(ctx.world, me)) node.owner = { id: me.user_id, label: handle };
  rankContributors(community);
  return { data: me.profile };
}

export function deleteProfile(ctx: Ctx): Reply<undefined> {
  ctx.world.community.profileRemoved = true;
  return { data: undefined };
}

export function myNodeList(ctx: Ctx): Reply<ContributorNode[]> {
  return { data: myNodes(ctx.world) };
}

export function myNode(ctx: Ctx): Reply<ContributorNode & { history: Series[] }> {
  const { node } = findMyNode(ctx);
  const view = myNodes(ctx.world).find((entry) => entry.id === node.id);
  if (!view) throw notFound('There is no node with this id in your account.');
  return { data: { ...view, history: nodeHistory(ctx, node, node.live.measurements_per_min) } };
}

export function updateMyNode(ctx: Ctx): Reply<ContributorNode> {
  const { world } = ctx;
  const { node } = findMyNode(ctx);
  const body = bodyObject(ctx);
  const settings = world.community.nodeSettings.get(node.id) ?? { public_visibility: 'aggregate' as const, location_override: false };
  if (typeof body.display_name === 'string') {
    if (body.display_name.trim().length > 60) throw invalid('display_name', 'Use at most 60 characters.');
    node.display_name = body.display_name.trim();
  }
  if (typeof body.paused === 'boolean') {
    node.paused = body.paused;
    node.status_reason = body.paused && node.status === 'online' ? 'Paused by the owner.' : node.status === 'online' ? '' : node.status_reason;
  }
  if (body.public_visibility !== undefined) {
    if (body.public_visibility !== 'aggregate' && body.public_visibility !== 'hidden') {
      throw invalid('public_visibility', 'Use "aggregate" or "hidden".');
    }
    settings.public_visibility = body.public_visibility;
  }
  if (body.location === null) settings.location_override = false;
  else if (typeof body.location === 'object' && body.location !== undefined) {
    const location = body.location as Record<string, unknown>;
    const code = typeof location.country === 'string' ? location.country.toUpperCase() : '';
    const country = countryByCode(code);
    if (!country) throw invalid('location.country', 'Enter the two letter code of a country.');
    node.country = country.code;
    node.continent = country.continent;
    node.region_name = typeof location.region_name === 'string' ? location.region_name.trim() : node.region_name;
    node.city = typeof location.city === 'string' ? location.city.trim() : node.city;
    node.geo_source = 'operator';
    settings.location_override = true;
  }
  world.community.nodeSettings.set(node.id, settings);
  touch(world);
  const view = myNodes(world).find((entry) => entry.id === node.id);
  if (!view) throw notFound('There is no node with this id in your account.');
  return { data: view };
}

export function retireMyNode(ctx: Ctx): Reply<undefined> {
  const { world } = ctx;
  const { index, node } = findMyNode(ctx);
  node.status = 'retired';
  node.status_reason = 'The node was retired by its owner.';
  node.health = 'unknown';
  node.online_since = null;
  node.live = emptyLive();
  world.community.me.nodes = world.community.me.nodes.filter((entry) => entry !== index);
  touch(world);
  recomputeCommunity(world);
  return { data: undefined };
}

export function claimNode(ctx: Ctx): Reply<ContributorNode> {
  const { world } = ctx;
  const { community } = world;
  const code = stringField(bodyObject(ctx), 'code');
  const index = /^[A-Za-z0-9-]{6,40}$/.test(code) ? community.claimable.shift() : undefined;
  const node = index === undefined ? undefined : world.nodes[index];
  // Wrong, used and expired codes get the same answer.
  if (index === undefined || !node) throw invalid('code', 'The code is not valid or was already used.');
  node.owner = { id: community.me.user_id, label: community.me.profile.handle };
  community.me.nodes.push(index);
  touch(world);
  recomputeCommunity(world);
  const view = myNodes(world).find((entry) => entry.id === node.id);
  if (!view) throw notFound('The claimed node could not be loaded.');
  return { data: view };
}

export function createPledge(ctx: Ctx): Reply<{ need: CoverageNeed; created_at: string; status: string }> {
  const { community } = ctx.world;
  const id = stringField(bodyObject(ctx), 'need_id');
  const found = community.needById.get(id);
  if (!found) throw invalid('need_id', 'There is no coverage need with this id.');
  if (!isOpenNeed(found)) throw conflict('This need is already met.');
  if (community.pledges.get(id)?.status === 'open') throw conflict('You already pledged to this need.');
  found.pledges += 1;
  const pledge = { created_at: iso(ctx.now), status: 'open' as const };
  community.pledges.set(id, pledge);
  return { data: { need: { ...found, pledged_by_me: true }, ...pledge } };
}

export function withdrawPledge(ctx: Ctx): Reply<undefined> {
  const { community } = ctx.world;
  const id = param(ctx, 'need_id');
  if (!community.pledges.has(id)) throw notFound('You have no pledge for this need.');
  community.pledges.delete(id);
  const found = community.needById.get(id);
  if (found) found.pledges = Math.max(0, found.pledges - 1);
  return { data: undefined };
}

export function exportMine(ctx: Ctx): Reply<Record<string, unknown>> {
  const { community } = ctx.world;
  return {
    data: {
      exported_at: iso(ctx.now),
      profile: community.profileRemoved ? null : community.me.profile,
      nodes: myNodes(ctx.world),
      score: community.me.score,
      achievements: community.me.achievements,
      pledges: [...community.pledges.entries()].map(([need_id, pledge]) => ({ need_id, ...pledge })),
    },
  };
}

// ---------------------------------------------------------------------------
// Operations center
// ---------------------------------------------------------------------------

function adminContributor(world: World, contributor: DemoContributor): AdminContributor {
  const { community } = world;
  const nodes = ownNodes(world, contributor);
  const { countries, asns } = places(nodes);
  const removed = contributor === community.me && community.profileRemoved;
  return {
    user_id: contributor.user_id,
    email: contributor.email,
    handle: removed ? null : contributor.profile.handle,
    display_name: contributor.profile.display_name,
    is_public: !removed && contributor.profile.is_public,
    on_leaderboard: !removed && contributor.profile.on_leaderboard && !contributor.excluded,
    hidden_by_admin: contributor.profile.hidden_by_admin,
    member_number: contributor.profile.member_number,
    joined_at: contributor.joined_at,
    nodes_total: nodes.length,
    nodes_online: nodes.filter((node) => node.status === 'online').length,
    nodes_quarantined: nodes.filter((node) => node.status === 'quarantined').length,
    countries: countries.length,
    asns: asns.length,
    score: contributor.score.eligible ? contributor.score.score : null,
    rank_overall: community.rankOverall.get(contributor.user_id) ?? null,
    achievements: orderAwards(contributor.achievements),
    flags: contributor.flags,
  };
}

const CONTRIBUTOR_LIST: ListSpec<AdminContributor> = {
  filters: {
    flag: (item, values) => (values.includes('any') ? item.flags.length > 0 : item.flags.some((flag) => oneOf(flag.code, values))),
    is_public: (item, values) => values.includes(String(item.is_public)),
    hidden_by_admin: (item, values) => values.includes(String(item.hidden_by_admin)),
  },
  search: (item) => [item.handle, item.email, item.display_name, item.member_number],
  sort: { flags: (item) => item.flags.length, achievements: (item) => item.achievements.length },
  defaultSort: '-score',
};

function findContributor(ctx: Ctx): DemoContributor {
  const found = ctx.world.community.byUserId.get(param(ctx, 'user_id'));
  if (!found) throw notFound('There is no contributor with this id.');
  return found;
}

export function adminContributors(ctx: Ctx): Reply<AdminContributor[]> {
  const rows = ctx.world.community.contributors.map((contributor) => adminContributor(ctx.world, contributor));
  return listReply(rows, ctx.query, CONTRIBUTOR_LIST);
}

export function adminContributorDetail(ctx: Ctx): Reply<AdminContributor> {
  const contributor = findContributor(ctx);
  const nodes = ownNodes(ctx.world, contributor).map((node) => ({
    id: node.id,
    name: node.name,
    status: node.status,
    country: node.country,
    asn: node.asn,
    trust_score: node.trust_score,
  }));
  // The contract names "nodes, score components, history" without a type. They ride along as extra keys.
  const detail = {
    ...adminContributor(ctx.world, contributor),
    nodes,
    components: contributor.score.components,
    history: [
      dailySeries(ctx.world, `contributor:${contributor.user_id}`, { key: 'score', label: 'Score per day', unit: 'count', base: contributor.score.score, daily: 0, jitter: 0.008, effect: 0, min: 0, max: 1000, digits: 0 }, 30, ctx.now),
    ],
  };
  return { data: detail };
}

export function adminAchievementAction(ctx: Ctx): Reply<AchievementAward[]> {
  const contributor = findContributor(ctx);
  const body = bodyObject(ctx);
  const key = stringField(body, 'key');
  const definition = achievementRules(ctx.world.community.settings).find((entry) => entry.key === key);
  if (!definition) throw invalid('key', 'There is no distinction with this key.');
  const grade = typeof body.grade === 'number' ? body.grade : 0;
  const maxGrade = definition.grades === 1 ? 0 : definition.grades;
  if (!Number.isInteger(grade) || grade < 0 || grade > maxGrade || (definition.grades > 1 && grade === 0)) {
    throw invalid('grade', definition.grades === 1 ? 'This distinction has one grade. Use 0.' : `Use a grade from 1 to ${definition.grades}.`);
  }
  if (body.action === 'award') {
    if (stringField(body, 'note') === '') throw invalid('note', 'Enter a note for the audit log.');
    contributor.achievements = [
      { key, grade, awarded_at: iso(ctx.now), context: {} },
      ...contributor.achievements.filter((award) => award.key !== key),
    ];
  } else if (body.action === 'revoke') {
    if (stringField(body, 'reason') === '') throw invalid('reason', 'Enter a reason for the audit log.');
    if (!contributor.achievements.some((award) => award.key === key)) throw conflict('The contributor does not hold this distinction.');
    contributor.achievements = contributor.achievements.filter((award) => award.key !== key);
  } else {
    throw invalid('action', 'Use "award" or "revoke".');
  }
  return { data: contributor.achievements };
}

export function adminModeration(ctx: Ctx): Reply<AdminContributor> {
  const { community } = ctx.world;
  const contributor = findContributor(ctx);
  const body = bodyObject(ctx);
  if (stringField(body, 'reason') === '') throw invalid('reason', 'Enter a reason for the audit log.');
  switch (body.action) {
    case 'hide':
      contributor.profile.hidden_by_admin = true;
      break;
    case 'unhide':
      contributor.profile.hidden_by_admin = false;
      break;
    case 'exclude_from_leaderboard':
      contributor.excluded = true;
      break;
    case 'include':
      contributor.excluded = false;
      break;
    case 'reset_handle': {
      const handle = `member-${contributor.profile.member_number ?? nextId(ctx.world, 'm')}`;
      community.byHandle.delete(contributor.profile.handle);
      contributor.profile.handle = handle;
      contributor.profile.display_name = handle;
      community.byHandle.set(handle, contributor);
      break;
    }
    default:
      throw invalid('action', 'Use hide, unhide, reset_handle, exclude_from_leaderboard or include.');
  }
  rankContributors(community);
  return { data: adminContributor(ctx.world, contributor) };
}

export function adminAchievements(ctx: Ctx): Reply<(AchievementDefinition & { holders: number })[]> {
  return { data: achievementCatalog(ctx.world.community) };
}

export function adminSettings(ctx: Ctx): Reply<CommunitySettings> {
  return { data: ctx.world.community.settings };
}

export function updateAdminSettings(ctx: Ctx): Reply<CommunitySettings> {
  const { settings } = ctx.world.community;
  const body = bodyObject(ctx);
  const errors: { field: string; message: string }[] = [];
  const next: CommunitySettings = { ...settings };
  for (const field of ['leaderboard_enabled', 'public_profiles_enabled'] as const) {
    if (body[field] === undefined) continue;
    if (typeof body[field] !== 'boolean') errors.push({ field, message: 'Use true or false.' });
    else next[field] = body[field];
  }
  for (const field of ['min_node_age_days', 'min_account_age_days', 'handle_change_interval_days'] as const) {
    const value = body[field];
    if (value === undefined) continue;
    if (typeof value !== 'number' || !Number.isInteger(value) || value < 0 || value > 365) {
      errors.push({ field, message: 'Use a whole number of days from 0 to 365.' });
    } else next[field] = value;
  }
  for (const field of ['founding_until', 'early_adopter_until'] as const) {
    const value = body[field];
    if (value === undefined) continue;
    if (value !== null && (typeof value !== 'string' || !Number.isFinite(Date.parse(value)))) {
      errors.push({ field, message: 'Use an RFC 3339 timestamp or null.' });
    } else next[field] = value;
  }
  if (body.founding_max_number !== undefined) {
    const value = body.founding_max_number;
    if (value !== null && (typeof value !== 'number' || !Number.isInteger(value) || value < 0)) {
      errors.push({ field: 'founding_max_number', message: 'Use a whole number or null.' });
    } else next.founding_max_number = value;
  }
  if (errors.length > 0) throw validation(errors);
  ctx.world.community.settings = next;
  return { data: next };
}

export function adminNeeds(ctx: Ctx): Reply<CoverageNeed[]> {
  return listReply(ctx.world.community.needs, ctx.query, {
    ...NEED_LIST,
    filters: {
      ...NEED_LIST.filters,
      open: (item, values) => values.includes(String(isOpenNeed(item))),
    },
    sort: {
      ...NEED_LIST.sort,
      status: (item) => (isOpenNeed(item) ? 'open' : 'closed'),
      scope_key: (item) => item.id,
    },
    // The whitelist of the server (community adminNeedSorts). The demo needs carry no opening and
    // closing times: those orders keep the tie order.
    sortable: [
      'priority',
      'level',
      'country',
      'scope_type',
      'scope_key',
      'nodes_current',
      'nodes_wanted',
      'status',
      'opened_at',
      'closed_at',
    ],
  });
}

export function recompute(ctx: Ctx): Reply<{ run_id: string }> {
  recomputeCommunity(ctx.world);
  return { data: { run_id: nextId(ctx.world, 'run') } };
}

export function communityStats(ctx: Ctx): Reply<Record<string, unknown>> {
  const { community } = ctx.world;
  const scores = community.contributors
    .filter((contributor) => contributor.score.eligible)
    .map((contributor) => contributor.score.score)
    .sort((a, b) => a - b);
  const at = (share: number) => scores[Math.min(scores.length - 1, Math.floor(scores.length * share))] ?? null;
  const bands: Record<string, number> = { '0 to 199': 0, '200 to 399': 0, '400 to 599': 0, '600 to 799': 0, '800 to 1000': 0 };
  const names = Object.keys(bands);
  for (const score of scores) {
    const name = names[Math.min(4, Math.floor(score / 200))];
    if (name) bands[name] = (bands[name] ?? 0) + 1;
  }
  return {
    data: {
      contributors: community.contributors.length,
      eligible: scores.length,
      public_profiles: community.contributors.filter((contributor) => contributor.profile.is_public).length,
      listed: community.rankOverall.size,
      flagged: community.contributors.filter((contributor) => contributor.flags.length > 0).length,
      joined_last_7_days: community.contributors.filter((contributor) => contributor.joinedDaysAgo <= 7).length,
      joined_last_30_days: community.contributors.filter((contributor) => contributor.joinedDaysAgo <= 30).length,
      open_needs: community.needs.filter(isOpenNeed).length,
      score: { median: at(0.5), p90: at(0.9), highest: scores[scores.length - 1] ?? null },
      score_distribution: bands,
      computed_at: iso(ctx.world.dayStart - 10 * MINUTE),
    },
  };
}

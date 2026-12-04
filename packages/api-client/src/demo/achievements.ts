/**
 * Distinctions of the demo world. Catalog, evaluation, progress and the filter of public contexts
 * follow backend/internal/community/achievements.go and views.go. The facts they read are the
 * facts of the demo world; where the demo has no history (trust level, IPv6 since), the comments
 * say what stands in for it.
 */

import type { AdminNode } from '../types';
import type {
  AchievementAward,
  AchievementDefinition,
  AchievementProgress,
  CommunitySettings,
  ContributorProfileSettings,
  CoverageNeed,
} from '../types-community';
import type { DemoContributor, World } from './model';
import { DAY, HOUR, iso } from './rng';

// ---------------------------------------------------------------------------
// Catalog
// ---------------------------------------------------------------------------

export interface AchievementRule extends Omit<AchievementDefinition, 'held_by_share'> {
  /** One per grade for graded distinctions, empty for single-grade ones. */
  thresholds: number[];
  unit: AchievementProgress['unit'] | null;
}

const PIONEER_MIN_PREFIXES = 8;
const IPV6_RARE_SHARE = 0.2;
const IPV6_RARE_MIN_OTHERS = 5;
const ACCESS_NODE_DAYS = 90;
const HIGH_AVAILABILITY_DAYS = 90;
const HIGH_AVAILABILITY_MIN_DAY = 85;

const LONG_TERM_DAYS = [183, 365, 730];
const AVAILABILITY_MARKS = [99.5, 99.9];
const TRUSTED_DAYS = [90, 180, 365];
const MULTI_MARKS = [3, 5, 10];
const PIONEER_MARKS = [1, 5, 15];
const GAP_MARKS = [1, 3, 10];

const MONTHS = [
  'January',
  'February',
  'March',
  'April',
  'May',
  'June',
  'July',
  'August',
  'September',
  'October',
  'November',
  'December',
];

/** "2 January 2006", as the backend writes the cutoffs into the criteria. */
function longDay(value: string): string {
  const date = new Date(value);
  return `${date.getUTCDate()} ${MONTHS[date.getUTCMonth()] ?? ''} ${date.getUTCFullYear()}`;
}

/** The catalog. The criteria of the limited distinctions state the cutoffs of the settings. */
export function achievementRules(settings: CommunitySettings): AchievementRule[] {
  const founding: string[] = [];
  if (settings.founding_until) {
    founding.push(
      `the first node of the account was validated before ${longDay(settings.founding_until)}`,
    );
  }
  if (settings.founding_max_number !== null) {
    founding.push(`the member number is at most ${settings.founding_max_number}`);
  }
  const noCutoff = 'No cutoff is set at present, so it cannot be earned.';
  const joined = founding.join(', or ');
  const foundingCriteria =
    joined === '' ? noCutoff : `${joined.charAt(0).toUpperCase()}${joined.slice(1)}.`;
  const earlyCriteria = settings.early_adopter_until
    ? `The first node of the account was validated before ${longDay(settings.early_adopter_until)}.`
    : noCutoff;
  const single = { grades: 1, thresholds: [], unit: null };
  return [
    {
      key: 'founding_contributor',
      category: 'founding',
      name: 'Founding Contributor',
      limited: true,
      ...single,
      description:
        'Operated a validated node while the network was being founded. Carries the member number.',
      criteria: foundingCriteria,
    },
    {
      key: 'early_adopter',
      category: 'founding',
      name: 'Early Adopter',
      limited: true,
      ...single,
      description: 'Joined with a validated node in the early phase of the network.',
      criteria: earlyCriteria,
    },
    {
      key: 'network_pioneer',
      category: 'coverage',
      name: 'Network Pioneer',
      limited: false,
      grades: 3,
      thresholds: PIONEER_MARKS,
      unit: 'nodes',
      description: 'Operated the first validated node in a country or in a network.',
      criteria:
        'Grade I: 1 first, grade II: 5 firsts, grade III: 15 firsts. A first is the first validated node in a country, ' +
        `or the first validated node in a network that announces at least ${PIONEER_MIN_PREFIXES} prefixes. ` +
        'Where the size of a network is not known, any network not observed before counts.',
    },
    {
      key: 'ipv6_pioneer',
      category: 'network',
      name: 'IPv6 Pioneer',
      limited: false,
      ...single,
      description:
        'Brought working IPv6 measurements to a country where they were missing or rare.',
      criteria:
        'Operated the first validated node with working IPv6 in a country, or a validated node with working IPv6 ' +
        `at a time when fewer than ${IPV6_RARE_SHARE * 100} % of at least ${IPV6_RARE_MIN_OTHERS} other validated nodes in the country had IPv6.`,
    },
    {
      key: 'gap_closer',
      category: 'coverage',
      name: 'Gap Closer',
      limited: false,
      grades: 3,
      thresholds: GAP_MARKS,
      unit: 'nodes',
      description: 'A node of the account closed an open coverage need.',
      criteria:
        'Grade I: 1 closed need, grade II: 3, grade III: 10. A need counts when it was open before the node was validated ' +
        'and its condition stayed away for the hysteresis period.',
    },
    {
      key: 'long_term_operator',
      category: 'longevity',
      name: 'Long-term Operator',
      limited: false,
      grades: 3,
      thresholds: LONG_TERM_DAYS,
      unit: 'days',
      description: 'Kept one node contributing without a break.',
      criteria:
        'Grade I: 6 months (183 days), grade II: 12 months (365 days), grade III: 24 months (730 days) of unbroken contribution by one node. ' +
        'A break is a period of more than 7 days without a heartbeat, or losing validation.',
    },
    {
      key: 'high_availability',
      category: 'reliability',
      name: 'High Availability',
      limited: false,
      grades: 2,
      thresholds: AVAILABILITY_MARKS,
      unit: 'percent',
      description: 'Kept a counted node online almost without interruption for 90 days.',
      criteria:
        `Grade I: 99.5 % uptime, grade II: 99.9 % uptime over 90 days for one counted node with at least ${HIGH_AVAILABILITY_MIN_DAY} days of heartbeat history in that period. ` +
        'Uptime is the share of 5-minute intervals with a heartbeat.',
    },
    {
      key: 'trusted_source',
      category: 'quality',
      name: 'Trusted Source',
      limited: false,
      grades: 3,
      thresholds: TRUSTED_DAYS,
      unit: 'days',
      description: 'Held the trust level trusted with one node for a long time.',
      criteria:
        'Grade I: 90 days, grade II: 180 days, grade III: 365 days at trust level trusted without interruption and without quarantine, for one node.',
    },
    {
      key: 'multi_network_operator',
      category: 'network',
      name: 'Multi-network Operator',
      limited: false,
      grades: 3,
      thresholds: MULTI_MARKS,
      unit: 'networks',
      description: 'Operates counted nodes in several networks.',
      criteria: 'Grade I: counted nodes in 3 distinct networks (ASNs), grade II: 5, grade III: 10.',
    },
    {
      key: 'multi_region_operator',
      category: 'coverage',
      name: 'Multi-region Operator',
      limited: false,
      grades: 3,
      thresholds: MULTI_MARKS,
      unit: 'countries',
      description: 'Operates counted nodes in several countries.',
      criteria: 'Grade I: counted nodes in 3 distinct countries, grade II: 5, grade III: 10.',
    },
    {
      key: 'access_network_contributor',
      category: 'network',
      name: 'Access Network Contributor',
      limited: false,
      ...single,
      description:
        'Operates a node on a residential or mobile access network. These vantage points are scarce.',
      criteria: `A counted node on a residential or mobile access network with ${ACCESS_NODE_DAYS} days of unbroken contribution.`,
    },
    {
      key: 'anchor_host',
      category: 'network',
      name: 'Anchor Host',
      limited: false,
      ...single,
      description: 'Operates an anchor: a node that other nodes measure against.',
      criteria: 'A counted node with the role anchor.',
    },
  ];
}

/** The catalog as the API sends it, without the thresholds. */
export function definitionOf(rule: AchievementRule): Omit<AchievementDefinition, 'held_by_share'> {
  const { thresholds: _thresholds, unit: _unit, ...definition } = rule;
  return definition;
}

// ---------------------------------------------------------------------------
// Facts of the whole network
// ---------------------------------------------------------------------------

/** A node that is validated now, with the time it was first seen validated. */
export interface ValidatedNode {
  node: AdminNode;
  at: number;
  owner: DemoContributor | null;
}

export interface DemoFirst {
  kind: 'country' | 'asn' | 'ipv6' | 'ipv6_early';
  scope: string;
  entry: ValidatedNode;
  counts: boolean;
}

export interface DemoClosure {
  need: CoverageNeed;
  entry: ValidatedNode;
  at: number;
}

export interface CommunityFacts {
  /** In the order of validation. */
  validated: ValidatedNode[];
  validatedAt: Map<string, number>;
  firsts: DemoFirst[];
  closures: DemoClosure[];
  /** Milestones of validated community nodes, with the time each was passed. */
  milestones: { nodes: number; at: number }[];
}

const VALIDATED = new Set<AdminNode['status']>([
  'online',
  'degraded',
  'offline',
  'maintenance',
  'updating',
  'quarantined',
]);

function isMilestone(count: number): boolean {
  if (count >= 10_000) return count % 10_000 === 0;
  if (count >= 1000) return count % 1000 === 0;
  return count >= 100 && count % 100 === 0;
}

function inScope(need: CoverageNeed, node: AdminNode): boolean {
  switch (need.scope_type) {
    case 'asn':
      return node.asn !== null && node.asn === need.asn;
    case 'region':
      return node.country === need.country && node.city === need.region_name;
    case 'access_type':
      return node.country === need.country && node.network_type === need.network_type;
    case 'ipv6':
      return node.country === need.country && node.has_ipv6;
    default:
      return node.country === need.country;
  }
}

/**
 * Firsts, closed needs and milestones, as the recomputation of the backend records them. A
 * community node counts as validated from the later of its registration and the day its owner
 * joined. The size of the demo networks is not known, so every first in a network counts.
 */
export function communityFacts(
  world: World,
  contributors: DemoContributor[],
  metNeeds: CoverageNeed[],
): CommunityFacts {
  const ownerOf = new Map<string, DemoContributor>();
  for (const contributor of contributors) {
    for (const index of contributor.nodes) {
      const node = world.nodes[index];
      if (node) ownerOf.set(node.id, contributor);
    }
  }
  const validated: ValidatedNode[] = [];
  for (const node of world.nodes) {
    if (!VALIDATED.has(node.status)) continue;
    const owner = ownerOf.get(node.id) ?? null;
    const registered = Date.parse(node.registered_at);
    validated.push({
      node,
      owner,
      at: owner ? Math.max(registered, Date.parse(owner.joined_at)) : registered,
    });
  }
  validated.sort((a, b) => a.at - b.at || (a.node.id < b.node.id ? -1 : 1));

  const firsts: DemoFirst[] = [];
  const seen = new Set<string>();
  const add = (kind: DemoFirst['kind'], scope: string, entry: ValidatedNode, counts: boolean) => {
    seen.add(`${kind}|${scope}`);
    firsts.push({ kind, scope, entry, counts });
  };
  // The state of each country before the node at hand: validated nodes and those with IPv6.
  // The demo has no separate time IPv6 started working, so it is the time of validation.
  const before = new Map<string, { nodes: number; ipv6: number }>();
  for (const entry of validated) {
    const { node } = entry;
    if (node.country && !seen.has(`country|${node.country}`))
      add('country', node.country, entry, true);
    if (node.asn !== null && !seen.has(`asn|${node.asn}`))
      add('asn', String(node.asn), entry, true);
    if (!node.country) continue;
    const state = before.get(node.country) ?? { nodes: 0, ipv6: 0 };
    if (node.has_ipv6) {
      if (!seen.has(`ipv6|${node.country}`)) {
        add('ipv6', node.country, entry, true);
      } else {
        const rare =
          state.nodes >= IPV6_RARE_MIN_OTHERS && state.ipv6 / state.nodes < IPV6_RARE_SHARE;
        add('ipv6_early', node.id, entry, rare);
      }
    }
    state.nodes += 1;
    if (node.has_ipv6) state.ipv6 += 1;
    before.set(node.country, state);
  }

  // A met need was closed by the latest node that arrived in its scope, after the hysteresis.
  const closures: DemoClosure[] = [];
  for (const need of metNeeds) {
    const entry = validated.filter((candidate) => inScope(need, candidate.node)).at(-1);
    if (entry) closures.push({ need, entry, at: Math.min(entry.at + DAY, world.dayStart - HOUR) });
  }

  const milestones: CommunityFacts['milestones'] = [];
  validated
    .filter((entry) => entry.owner !== null)
    .forEach((entry, index) => {
      if (isMilestone(index + 1)) milestones.push({ nodes: index + 1, at: entry.at });
    });

  return {
    validated,
    validatedAt: new Map(validated.map((entry) => [entry.node.id, entry.at])),
    firsts,
    closures,
    milestones,
  };
}

// ---------------------------------------------------------------------------
// Evaluation of one contributor
// ---------------------------------------------------------------------------

interface Measured {
  value: number;
  node: string | null;
  context: AchievementAward['context'];
  /** When the value reached each threshold, or when a single-grade distinction was earned. */
  times: number[];
}

export interface EvaluationInput {
  world: World;
  contributor: DemoContributor;
  /** Nodes of the contributor that count toward the score. */
  counted: AdminNode[];
  facts: CommunityFacts;
  settings: CommunitySettings;
  uptime: (node: AdminNode) => number | null;
}

export interface Evaluation {
  /** The highest grade of each distinction, newest first. */
  awards: AchievementAward[];
  /** Node behind each award, by key. Decides whether the place of the award may be shown. */
  awardNodes: Map<string, string>;
  /** Current value of each distinction, for the progress to the next grade. */
  values: Map<string, number>;
}

/** Times at which a growing list of dated items reached each threshold. */
function reachedAt(times: number[], thresholds: number[]): number[] {
  const sorted = [...times].sort((a, b) => a - b);
  return thresholds.map((threshold) => sorted[threshold - 1] ?? Number.POSITIVE_INFINITY);
}

/** Days of trust are not recorded in the demo: a trusted node counts as trusted from 30 days after validation. */
const TRUST_LAG = 30 * DAY;

function measure(input: EvaluationInput): Map<string, Measured> {
  const { world, contributor, facts, settings } = input;
  const out = new Map<string, Measured>();
  const now = world.dayStart;
  const minNodeAge = settings.min_node_age_days * DAY;

  const own = facts.validated.filter((entry) => entry.owner === contributor);
  const firstNodeAt = own[0]?.at;
  if (firstNodeAt !== undefined) {
    const member = contributor.profile.member_number;
    const byTime =
      settings.founding_until !== null && firstNodeAt < Date.parse(settings.founding_until);
    const byNumber =
      settings.founding_max_number !== null &&
      member !== null &&
      member <= settings.founding_max_number;
    if (byTime || byNumber) {
      out.set('founding_contributor', {
        value: 1,
        node: null,
        context: member !== null ? { member_number: member } : {},
        times: [firstNodeAt],
      });
    }
    if (
      settings.early_adopter_until !== null &&
      firstNodeAt < Date.parse(settings.early_adopter_until)
    ) {
      out.set('early_adopter', {
        value: 1,
        node: null,
        context: { since: iso(firstNodeAt).slice(0, 7) },
        times: [firstNodeAt],
      });
    }
  }

  const mine = facts.firsts
    .filter((first) => first.entry.owner === contributor && first.counts)
    .sort((a, b) => a.entry.at - b.entry.at || (a.kind + a.scope < b.kind + b.scope ? -1 : 1));
  const pioneer = mine.filter((first) => first.kind === 'country' || first.kind === 'asn');
  const earliest = pioneer[0];
  if (earliest) {
    const context: AchievementAward['context'] =
      earliest.kind === 'country' ? { country: earliest.scope } : { asn: Number(earliest.scope) };
    context.firsts = pioneer.length;
    out.set('network_pioneer', {
      value: pioneer.length,
      node: earliest.entry.node.id,
      context,
      times: reachedAt(
        pioneer.map((first) => first.entry.at),
        PIONEER_MARKS,
      ),
    });
  }
  const ipv6 = mine.find((first) => first.kind === 'ipv6' || first.kind === 'ipv6_early');
  if (ipv6) {
    out.set('ipv6_pioneer', {
      value: 1,
      node: ipv6.entry.node.id,
      context: { country: ipv6.entry.node.country ?? '' },
      times: [ipv6.entry.at],
    });
  }

  const closures = facts.closures
    .filter((closure) => closure.entry.owner === contributor)
    .sort((a, b) => a.at - b.at);
  const firstClosure = closures[0];
  if (firstClosure) {
    const context: AchievementAward['context'] = {
      need: firstClosure.need.reason_code,
      closed: closures.length,
    };
    if (firstClosure.need.country) context.country = firstClosure.need.country;
    out.set('gap_closer', {
      value: closures.length,
      node: firstClosure.entry.node.id,
      context,
      times: reachedAt(
        closures.map((closure) => closure.at),
        GAP_MARKS,
      ),
    });
  }

  let long: Measured | null = null;
  let available: Measured | null = null;
  let trusted: Measured | null = null;
  const networks = new Map<number, number>();
  const countries = new Map<string, number>();
  const counted = [...input.counted].sort((a, b) => (a.id < b.id ? -1 : 1));
  for (const node of counted) {
    const since = facts.validatedAt.get(node.id);
    // A node counts once it has been validated for the minimum age, counted from the day its
    // owner joined.
    if (since === undefined || since + minNodeAge > now) continue;
    const days = (now - since) / DAY;
    if (days > (long?.value ?? 0)) {
      long = {
        value: days,
        node: node.id,
        context: {},
        times: LONG_TERM_DAYS.map((mark) => since + mark * DAY),
      };
    }
    const uptime = input.uptime(node);
    if (
      uptime !== null &&
      days >= HIGH_AVAILABILITY_DAYS &&
      uptime * 100 > (available?.value ?? 0)
    ) {
      const at = since + HIGH_AVAILABILITY_DAYS * DAY;
      available = {
        value: uptime * 100,
        node: node.id,
        context: {},
        times: AVAILABILITY_MARKS.map(() => at),
      };
    }
    if (node.trust_level === 'trusted') {
      const trustedSince = since + TRUST_LAG;
      const trustedDays = (now - trustedSince) / DAY;
      if (trustedDays > (trusted?.value ?? 0)) {
        trusted = {
          value: trustedDays,
          node: node.id,
          context: {},
          times: TRUSTED_DAYS.map((mark) => trustedSince + mark * DAY),
        };
      }
    }
    const countsFrom = since + minNodeAge;
    if (node.asn !== null)
      networks.set(node.asn, Math.min(networks.get(node.asn) ?? countsFrom, countsFrom));
    if (node.country)
      countries.set(node.country, Math.min(countries.get(node.country) ?? countsFrom, countsFrom));
    if (
      (node.network_type === 'RES' || node.network_type === 'MOB') &&
      days >= ACCESS_NODE_DAYS &&
      !out.has('access_network_contributor')
    ) {
      out.set('access_network_contributor', {
        value: 1,
        node: node.id,
        context: { network_type: node.network_type },
        times: [since + ACCESS_NODE_DAYS * DAY],
      });
    }
    if (node.role === 'anchor' && !out.has('anchor_host')) {
      out.set('anchor_host', { value: 1, node: node.id, context: {}, times: [countsFrom] });
    }
  }
  if (long) out.set('long_term_operator', { ...long, context: { days: Math.floor(long.value) } });
  if (available)
    out.set('high_availability', {
      ...available,
      context: { uptime_percent: round4(available.value) },
    });
  if (trusted)
    out.set('trusted_source', { ...trusted, context: { days: Math.floor(trusted.value) } });
  if (networks.size > 0) {
    out.set('multi_network_operator', {
      value: networks.size,
      node: null,
      context: { networks: networks.size },
      times: reachedAt([...networks.values()], MULTI_MARKS),
    });
  }
  if (countries.size > 0) {
    out.set('multi_region_operator', {
      value: countries.size,
      node: null,
      context: { countries: countries.size },
      times: reachedAt([...countries.values()], MULTI_MARKS),
    });
  }
  return out;
}

function round4(value: number): number {
  return Math.round(value * 10_000) / 10_000;
}

/** Every distinction the facts justify, at its highest grade. */
export function evaluateAchievements(input: EvaluationInput): Evaluation {
  const { world, contributor } = input;
  const values = measure(input);
  const joined = Date.parse(contributor.joined_at);
  const awards: AchievementAward[] = [];
  const awardNodes = new Map<string, string>();
  for (const rule of achievementRules(input.settings)) {
    const measured = values.get(rule.key);
    if (!measured) continue;
    const grade =
      rule.grades > 1 ? rule.thresholds.filter((mark) => measured.value >= mark).length : 0;
    if (rule.grades > 1 && grade === 0) continue;
    const time = measured.times[Math.max(0, grade - 1)] ?? world.dayStart;
    const at = Math.min(world.dayStart - HOUR, Math.max(joined, time));
    awards.push({ key: rule.key, grade, awarded_at: iso(at), context: measured.context });
    if (measured.node !== null) awardNodes.set(rule.key, measured.node);
  }
  awards.sort((a, b) => (a.awarded_at < b.awarded_at ? 1 : a.awarded_at > b.awarded_at ? -1 : 0));
  return {
    awards,
    awardNodes,
    values: new Map([...values].map(([key, entry]) => [key, entry.value])),
  };
}

/** For every graded distinction, the next grade the contributor does not hold yet. */
export function achievementProgress(
  rules: AchievementRule[],
  awards: AchievementAward[],
  values: Map<string, number>,
): AchievementProgress[] {
  const out: AchievementProgress[] = [];
  for (const rule of rules) {
    if (rule.grades <= 1 || rule.unit === null) continue;
    const held = awards
      .filter((award) => award.key === rule.key)
      .reduce((max, award) => Math.max(max, award.grade), 0);
    const target = rule.thresholds[held];
    if (target === undefined) continue;
    const value = values.get(rule.key) ?? 0;
    out.push({
      key: rule.key,
      next_grade: held + 1,
      current: rule.unit === 'percent' ? round4(value) : Math.floor(value),
      target,
      unit: rule.unit,
    });
  }
  return out;
}

// ---------------------------------------------------------------------------
// Public views
// ---------------------------------------------------------------------------

const NEUTRAL_CONTEXT_KEYS = new Set([
  'member_number',
  'firsts',
  'days',
  'closed',
  'need',
  'networks',
  'countries',
  'uptime_percent',
  'network_type',
  'key',
  'grade',
  'reason_code',
  'scope_type',
  'nodes',
]);

type Visibility = Pick<
  ContributorProfileSettings,
  'show_countries' | 'show_networks' | 'show_since'
>;

/**
 * What a viewer may see of an award context or event params. anon marks facts of a node its
 * owner hides from public views. Keys starting with "_" never leave the server.
 */
export function publicContext(
  context: AchievementAward['context'],
  visibility: Visibility,
  anon: boolean,
): AchievementAward['context'] {
  const out: AchievementAward['context'] = {};
  for (const [key, value] of Object.entries(context)) {
    if (key.startsWith('_')) continue;
    const shown =
      NEUTRAL_CONTEXT_KEYS.has(key) ||
      (key === 'country' && visibility.show_countries && !anon) ||
      ((key === 'asn' || key === 'as_name') && visibility.show_networks && !anon) ||
      (key === 'since' && visibility.show_since);
    if (shown) out[key] = value;
  }
  return out;
}

const AWARD_ORDER: Record<string, number> = { founding_contributor: 0, early_adopter: 1 };

/** Limited distinctions first, then higher grades, then newer awards. */
export function orderAwards(awards: AchievementAward[]): AchievementAward[] {
  return [...awards].sort((a, b) => {
    const oa = AWARD_ORDER[a.key];
    const ob = AWARD_ORDER[b.key];
    if ((oa === undefined) !== (ob === undefined)) return oa === undefined ? 1 : -1;
    if (oa !== undefined && ob !== undefined && oa !== ob) return oa - ob;
    if (a.grade !== b.grade) return b.grade - a.grade;
    return a.awarded_at < b.awarded_at ? 1 : a.awarded_at > b.awarded_at ? -1 : 0;
  });
}

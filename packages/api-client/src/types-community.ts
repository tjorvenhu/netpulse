/**
 * Community and contributor API contract. Same rules as types.ts.
 * Endpoint list: docs/api/contract-community.md
 *
 * Privacy rules that every shape here follows:
 *  - Public shapes carry a handle, never an email address or user id.
 *  - Public shapes never carry node names, node ids, IP addresses, prefixes,
 *    cities or coordinates. The finest public place is a country, and only if
 *    the contributor switched that on.
 *  - Counts that could single out one household are published only as part of
 *    a profile whose owner made it public.
 */

import type {
  Envelope, IncidentSummary, MeasurementType, NetworkType, NodeStatus, Series, TrustLevel,
} from "./types";

export type { Envelope };

// ---------------------------------------------------------------------------
// Contribution score
// ---------------------------------------------------------------------------

/**
 * 0..1000. Rewards reliable, trustworthy, rare vantage points. It does not
 * grow with request volume and grows only weakly with the number of nodes.
 * Formula and limits: docs/community/contribution-score.md
 */
export interface ContributionScore {
  score: number;
  eligible: boolean;               // false until the minimum age and validation rules are met
  not_eligible_reason: string | null;
  components: ScoreComponent[];
  perspectives: number;            // independent vantage points after deduplication
  nodes_counted: number;
  nodes_total: number;
  computed_at: string;
}

export interface ScoreComponent {
  key: "reliability" | "data_quality" | "coverage" | "network_diversity" | "longevity";
  label: string;
  /** Normalized result of the component, 0..1. */
  value: number;
  points: number;
  max_points: number;
  /** One plain sentence about what moved the value, e.g. "3 of 4 nodes were online more than 99 % of the last 30 days." */
  explanation: string;
}

// ---------------------------------------------------------------------------
// Achievements
// ---------------------------------------------------------------------------

/** Categories of backend/internal/community/achievements.go. */
export type AchievementCategory = "founding" | "coverage" | "network" | "reliability" | "quality" | "longevity";

/**
 * Definition of a distinction. The frontend translates name and description by key
 * (contrib.achievement.<key>), the English texts here are the fallback. The catalog and its
 * criteria: docs/community/achievements.md
 */
export interface AchievementDefinition {
  /**
   * founding_contributor, early_adopter, network_pioneer, ipv6_pioneer, gap_closer,
   * long_term_operator, high_availability, trusted_source, multi_network_operator,
   * multi_region_operator, access_network_contributor, anchor_host
   */
  key: string;
  category: AchievementCategory;
  name: string;
  description: string;
  /** How it is earned, stated exactly. */
  criteria: string;
  /** 1 for single-grade distinctions, up to 3 for graded ones (shown as I, II, III). */
  grades: number;
  /** Limited distinctions can no longer be earned after a cutoff (founding, early adopter). */
  limited: boolean;
  /** Share of eligible contributors who hold it, 0..1. null while too few contributors exist to say. */
  held_by_share: number | null;
}

export interface AchievementAward {
  key: string;
  grade: number;                   // 0 for single-grade
  awarded_at: string;
  /**
   * Facts behind the award that are safe to show. Neutral keys: member_number, firsts, days,
   * closed, need, networks, countries, uptime_percent, network_type. country, asn and as_name
   * appear only with show_countries or show_networks and never for a node its owner hides.
   * since (YYYY-MM) only with show_since.
   */
  context: Record<string, string | number>;
}

/** The way to the next grade of a graded distinction. current is whole except for percent. */
export interface AchievementProgress {
  key: string;
  next_grade: number;
  current: number;
  target: number;
  unit: "days" | "nodes" | "countries" | "networks" | "percent";
}

// ---------------------------------------------------------------------------
// Own dashboard (GET /api/v1/me/contributor)
// ---------------------------------------------------------------------------

export interface ContributorProfileSettings {
  handle: string;
  display_name: string;
  bio: string;
  website: string;
  is_public: boolean;
  on_leaderboard: boolean;
  show_countries: boolean;
  show_networks: boolean;
  show_since: boolean;
  member_number: number | null;
  hidden_by_admin: boolean;
  /** Earliest time the handle may be changed again. */
  handle_change_allowed_at: string | null;
}

export interface ContributorDashboard {
  profile: ContributorProfileSettings | null;   // null until the user created a profile
  totals: {
    nodes_total: number;
    nodes_online: number;
    nodes_pending: number;
    countries: number;
    asns: number;
    network_types: Partial<Record<NetworkType, number>>;
    ipv6_nodes: number;
    measurements_24h: number | null;
    measurements_30d: number | null;
    measurements_total: number | null;
    success_rate_30d: number | null;     // 0..1
    uptime_30d: number | null;           // 0..1, mean over own nodes
    traffic_bytes_30d: number | null;
    /** Own share of all measurements of the network over 30 days, 0..1. Context, not a goal. */
    network_share_30d: number | null;
  };
  score: ContributionScore;
  rank: { overall: number | null; reliability: number | null; coverage: number | null; of: number } | null;
  nodes: ContributorNode[];
  achievements: AchievementAward[];
  progress: AchievementProgress[];
  /** What the own nodes add: gaps they closed or keep closed. */
  impact: {
    only_node_in_countries: string[];
    only_node_in_asns: { asn: number; name: string }[];
    needs_closed: CoverageNeed[];
  };
  /** Open gaps the user could plausibly close, nearest first. */
  suggestions: CoverageNeed[];
  pledges: { need: CoverageNeed; created_at: string; status: "open" | "fulfilled" | "withdrawn" | "expired" }[];
  history: Series[];                     // measurements per day, uptime per day, score per day
  /**
   * Countries and networks of the own public nodes in which the user is the only operator of
   * community nodes. A public list of countries or networks would tie those nodes to the profile.
   */
  exposure?: ProfileExposure;
}

export interface ProfileExposure {
  countries: string[];
  networks: { asn: number; name: string }[];
}

/** A node as its owner sees it. Contains data that is never public. */
export interface ContributorNode {
  id: string;
  name: string;
  display_name: string;
  status: NodeStatus;
  status_reason: string;
  trust_level: TrustLevel;
  trust_score: number;
  paused: boolean;
  public_visibility: "aggregate" | "hidden";
  country: string | null;
  region_name: string;
  city: string;
  location_override: boolean;
  asn: number | null;
  as_name: string;
  network_type: NetworkType;
  has_ipv4: boolean;
  has_ipv6: boolean;
  agent_version: string;
  update_available: string | null;
  profile: string;
  registered_at: string;
  last_heartbeat_at: string | null;
  types: MeasurementType[];
  missing_capabilities: Record<string, string>;
  stats: {
    uptime_30d: number | null;
    measurements_24h: number | null;
    measurements_30d: number | null;
    success_rate_30d: number | null;
    traffic_bytes_24h: number | null;
    traffic_bytes_30d: number | null;
    cpu_percent: number | null;
    memory_rss_mb: number | null;
    assignments: number;
  };
  contribution: {
    counted: boolean;
    not_counted_reason: string | null;
    rarity: number;                      // 0..1
    rarity_reasons: { code: string; text: string }[];
    /** False when another own node already covers the same vantage point. */
    is_representative: boolean;
  };
  local_limits: Record<string, unknown>;
}

export type ContributorNodePatch = Partial<{
  display_name: string;
  paused: boolean;
  public_visibility: "aggregate" | "hidden";
  /** Operator correction of the estimated location. City level at most. */
  location: { country: string; region_name: string; city: string } | null;
}>;

// ---------------------------------------------------------------------------
// Public community (GET /api/v1/community/...)
// ---------------------------------------------------------------------------

export interface PublicContributor {
  handle: string;
  display_name: string;
  bio: string;
  website: string;
  member_number: number | null;
  contributing_since: string | null;     // YYYY-MM, only if show_since
  score: number | null;                  // only if on_leaderboard
  rank_overall: number | null;
  /** Counts are shown for public profiles. Lists only with the matching switch. */
  nodes: number;
  perspectives: number;
  uptime_30d: number | null;
  countries: string[] | null;            // null unless show_countries
  countries_count: number;
  networks: { asn: number; name: string }[] | null;   // null unless show_networks
  networks_count: number;
  ipv6: boolean;
  achievements: AchievementAward[];
  components: ScoreComponent[] | null;   // only if on_leaderboard
}

export type LeaderboardBoard = "overall" | "reliability" | "coverage" | "newcomers";
export type LeaderboardPeriod = "all" | "30d";

export interface Leaderboard {
  board: LeaderboardBoard;
  period: LeaderboardPeriod;
  /** How the board is ordered, in one sentence. */
  basis: string;
  contributors_listed: number;
  /** Contributors who take part without being listed. Shown so the list is not mistaken for the whole community. */
  contributors_unlisted: number;
  entries: LeaderboardEntry[];
  computed_at: string;
}

export interface LeaderboardEntry {
  rank: number;
  handle: string;
  display_name: string;
  score: number;
  /** The value the board is ordered by, with its unit, e.g. 0.998 uptime or 412 coverage points. */
  board_value: number;
  board_unit: "points" | "ratio";
  perspectives: number;
  countries_count: number;
  networks_count: number;
  top_achievements: AchievementAward[];  // max 3
  member_number: number | null;
}

export interface CommunityOverview {
  totals: {
    contributors: number;                // accounts with at least one validated node
    public_profiles: number;
    community_nodes_online: number;
    countries: number;
    asns: number;
    measurements_30d: number | null;
    community_share_of_nodes: number | null;   // 0..1
  };
  feed: CommunityEvent[];
  recent_achievements: { handle: string; display_name: string; award: AchievementAward }[];
  open_needs: number;
  top_needs: CoverageNeed[];
}

/**
 * An entry of the public feed. The frontend picks its sentence from kind and params.
 * Params per kind:
 *  - network_milestone: {nodes}, the number of validated community nodes reached
 *  - country_first: {country}
 *  - need_closed: {reason_code, scope_type, country}, country may be ""
 *  - achievement: {key, grade} plus the public context of the award
 * Params whose name starts with "_" never leave the server.
 */
export interface CommunityEvent {
  id: string;
  at: string;
  kind: "network_milestone" | "country_first" | "need_closed" | "achievement";
  /** community.event.<kind>. */
  message_key: string;
  params: Record<string, string | number>;
  /**
   * Only for public profiles. country_first and need_closed carry it only when the owner shows
   * countries (need_closed of a network also networks) and the node is not hidden.
   */
  handle: string | null;
}

// ---------------------------------------------------------------------------
// Coverage map (GET /api/v1/community/coverage-map)
// ---------------------------------------------------------------------------

export type NeedLevel = "none" | "low" | "medium" | "high" | "critical";

export interface CoverageMap {
  summary: {
    countries_total: number;
    countries_with_nodes: number;
    countries_without_nodes: number;
    open_needs: number;
    critical_needs: number;
    asns_observed: number;
  };
  countries: CoverageCountry[];
  needs: CoverageNeed[];                 // open needs, highest priority first, capped
  computed_at: string;
}

export interface CoverageCountry {
  code: string;
  name: string;
  continent: string;
  nodes_online: number;
  asns: number;
  network_types: Partial<Record<NetworkType, number>>;
  ipv6_nodes: number;
  nodes_wanted: number;
  need_level: NeedLevel;
  open_needs: number;
  /** True when the nodes of the country are a group below the minimum: the counts are 0 and mean withheld. */
  suppressed?: boolean;
}

export interface CoverageNeed {
  id: string;
  scope_type: "country" | "region" | "asn" | "access_type" | "ipv6";
  country: string | null;
  region_name: string;
  asn: number | null;
  as_name: string;
  network_type: NetworkType | "";
  level: Exclude<NeedLevel, "none">;
  priority: number;                      // 0..100
  reason_code: "no_nodes" | "too_few_nodes" | "no_residential" | "no_mobile" | "no_ipv6" | "major_network_missing" | "single_network";
  nodes_current: number;
  nodes_wanted: number;
  pledges: number;
  lat: number | null;
  lon: number | null;
  /** Set for a signed-in user. */
  pledged_by_me?: boolean;
  /** True when the nodes of the scope are a group below the minimum: nodes_current is 0 and means withheld. */
  suppressed?: boolean;
}

// ---------------------------------------------------------------------------
// Admin (GET /api/admin/v1/community/...)
// ---------------------------------------------------------------------------

export interface AdminContributor {
  user_id: string;
  email: string;
  handle: string | null;
  display_name: string;
  is_public: boolean;
  on_leaderboard: boolean;
  hidden_by_admin: boolean;
  member_number: number | null;
  joined_at: string;
  nodes_total: number;
  nodes_online: number;
  nodes_quarantined: number;
  countries: number;
  asns: number;
  score: number | null;
  rank_overall: number | null;
  achievements: AchievementAward[];
  /** Signals an operator should look at: many nodes in one /24, synchronized enrollment, score jumps. */
  flags: { code: string; text: string }[];
}

export interface CommunitySettings {
  leaderboard_enabled: boolean;
  public_profiles_enabled: boolean;
  /** Contributors whose first node was validated before this time, or whose member number is at most founding_max_number, are Founding Contributors. */
  founding_until: string | null;
  founding_max_number: number | null;
  early_adopter_until: string | null;
  min_node_age_days: number;             // before a node counts toward the score
  min_account_age_days: number;          // before a contributor is ranked
  handle_change_interval_days: number;
}

/**
 * One finished recomputation (GET /community/runs, GET /community/runs/{id}).
 * POST /community/recompute returns its id. A run writes its row when it
 * ends, so a run in progress is not listed.
 */
export interface CommunityRun {
  id: string;
  started_at: string;
  finished_at: string;
  trigger: "interval" | "manual";
  status: "success" | "failed";
  duration_ms: number;
  /** Counts of the run: contributors, nodes, nodes_counted, needs_open, needs_closed, awards_granted, members_added, events. Empty after an early failure. */
  stats: Record<string, number>;
  error: string;
}

export type AdminAchievementAction =
  | { action: "award"; key: string; grade: number; note: string }
  | { action: "revoke"; key: string; grade: number; reason: string };

export type { IncidentSummary };

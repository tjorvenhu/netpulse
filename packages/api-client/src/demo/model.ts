import type {
  AdminNode,
  AdminTarget,
  IncidentSummary,
  LocalizedText,
  MeasurementPlan,
  NetworkType,
  NodeEvent,
  ObservedState,
} from '../types';
import type { AdminRecord, SavedView } from '../types-additions';
import type {
  AchievementAward,
  CommunitySettings,
  ContributionScore,
  ContributorProfileSettings,
  CoverageNeed,
} from '../types-community';
import type { GeoCountry } from './geo';

export interface DemoNetwork {
  asn: number;
  name: string;
  org_name: string;
  country: string;
  network_type: NetworkType;
  /** A real, well known network. Its measured values are synthetic all the same. */
  real: boolean;
  website: string;
  rir: string;
  prefixes_v4: number;
  prefixes_v6: number;
  /** Share of the nodes of its country, used while the world is built. */
  weight: number;
}

/** What is needed to move a node through time without rebuilding it. */
export interface NodeClock {
  /** Heartbeat interval in ms and the offset of the node within it. */
  interval: number;
  phase: number;
  /** Live values while the node reports. Restored when it comes back. */
  live: AdminNode['live'];
  /** Times in ms behind last_heartbeat_at and last_result_at, so a sync formats only what moved. */
  beat?: number | undefined;
  result?: number | undefined;
}

export interface DemoTarget {
  admin: AdminTarget;
  description: string;
  operator: string | null;
  state: ObservedState;
  nodes: number;
  asns: number;
  latency: number | null;
  p95: number | null;
  success: number | null;
  successChange: number | null;
  loss: number | null;
  measurements: number;
}

export type IncidentKind = 'isp_outage' | 'dns_degradation' | 'routing_anomaly' | 'generated';

export interface DemoIncident {
  summary: IncidentSummary;
  kind: IncidentKind;
  /** Seed of everything derived from the incident later (timeline, evidence, charts). */
  seed: number;
  lat: number | null;
  lon: number | null;
  radius_km: number | null;
  targetSlug: string | null;
  prefix: string | null;
  text: {
    summary: string;
    observations: string[];
    hypotheses: string[];
    confirmed_cause: string | null;
    explanation: string[];
    /** The generated sentences above as keys with params, as the server sends them. */
    summary_text?: LocalizedText;
    observations_text?: LocalizedText[];
    hypotheses_text?: LocalizedText[];
  };
  startMs: number;
  endMs: number | null;
}

export interface DemoContributor {
  user_id: string;
  email: string;
  profile: ContributorProfileSettings;
  /** Days before the start of the world day. */
  joinedDaysAgo: number;
  joined_at: string;
  /** Indexes into World.nodes. */
  nodes: number[];
  score: ContributionScore;
  uptime_30d: number | null;
  coveragePoints: number;
  /** The highest grade of each distinction, newest first. */
  achievements: AchievementAward[];
  /** Node id behind each award, by key. A hidden node keeps the place of the award private. */
  awardNodes: Map<string, string>;
  /** Current value of each distinction, for the progress to the next grade. */
  achievementValues: Map<string, number>;
  flags: { code: string; text: string }[];
  excluded: boolean;
}

export interface CommunityWorld {
  contributors: DemoContributor[];
  byHandle: Map<string, DemoContributor>;
  byUserId: Map<string, DemoContributor>;
  /** The contributor behind the demo web session. */
  me: DemoContributor;
  /** True after the demo user deleted the profile. The account and its nodes stay. */
  profileRemoved: boolean;
  needs: CoverageNeed[];
  needById: Map<string, CoverageNeed>;
  /** Need ids the demo user pledged to, with the time of the pledge. */
  pledges: Map<string, { created_at: string; status: 'open' | 'fulfilled' | 'withdrawn' | 'expired' }>;
  settings: CommunitySettings;
  /** Ranks among listed contributors, by user id. */
  rankOverall: Map<string, number>;
  /** Indexes of pending nodes that a claim code can attach to the demo user. */
  claimable: number[];
  nodeSettings: Map<string, { public_visibility: 'aggregate' | 'hidden'; location_override: boolean }>;
}

export interface Outage {
  network: DemoNetwork;
  /** Node ids that stopped reporting. */
  affected: string[];
  /** Nodes of the network before the outage. */
  total: number;
  startMs: number;
}

export interface World {
  seed: number;
  /** UTC day index the world is anchored to. Timestamps of slow things derive from its start. */
  day: number;
  dayStart: number;
  /** Bumped by every mutation of a node, so aggregates know when to recompute. */
  revision: number;
  syncedSec: number;
  buildMs: number;

  countries: readonly GeoCountry[];
  networks: DemoNetwork[];
  networkByAsn: Map<number, DemoNetwork>;
  missingNetworks: DemoNetwork[];

  nodes: AdminNode[];
  nodeIndex: Map<string, number>;
  clocks: NodeClock[];
  /** Events written by node actions in this session, newest first. */
  nodeEvents: Map<string, NodeEvent[]>;
  outage: Outage;
  /** Ids of the four nodes that belong to the demo web user. */
  demoNodeIds: string[];

  targets: DemoTarget[];
  targetById: Map<string, DemoTarget>;
  targetBySlug: Map<string, DemoTarget>;

  incidents: DemoIncident[];
  plans: MeasurementPlan[];
  /** `manual` holds the times of runs an operator started in this session, newest first. */
  scheduler: { enabled: boolean; emergency_stop: boolean; stopped_at: number | null; manual: number[] };
  savedViews: SavedView[];
  community: CommunityWorld;
  records: Map<string, AdminRecord[]>;
  counter: number;
}

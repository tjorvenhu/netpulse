/**
 * The shapes of client-admin-ops.ts. Most are generated from the Go handlers (types-admin.ts,
 * types-public.ts) and only re-exported here; the generated files are not exported wholesale
 * because some of their names differ from the hand-written contract (SavedView, SearchResult).
 * The rest are written by hand for handlers whose Go types are not generated.
 */

import type { Series } from './types';
import type {
  AchievementAward,
  AdminContributor,
  CommunitySettings,
  ContributorNode,
  CoverageNeed,
  ScoreComponent,
} from './types-community';

export type {
  AdminAPIKey,
  AdminIncident,
  AdminIncidentDetail,
  AdminIncidentEvent,
  AdminIncidentEvidence,
  AdminRoutingEvent,
  Anomaly,
  AnomalyGroup,
  APIKeyCreate,
  AuditLog,
  ChannelCreate,
  ChannelPatch,
  ChannelTestResult,
  ClickHouseStorage,
  ClickHouseTable,
  Concentration,
  Correlation,
  CorrelationActivity,
  CorrelationSetting,
  Delivery,
  ExternalStatusEvent,
  IDLabel,
  IDName,
  IncidentCreate,
  IncidentEventCreate,
  IncidentPatch,
  LogEntry,
  Logs,
  ManageChannel,
  ManageRule,
  ManageRuleFilter,
  Pipeline,
  PostgresStorage,
  PostgresTable,
  PrefixCluster,
  QueueInfo,
  Release,
  ReleaseArtifact,
  ReleaseCreate,
  ReleaseManifest,
  ReleasePatch,
  Report,
  ReportPatch,
  RetentionChange,
  RetentionPatch,
  RetentionResult,
  RetentionSetting,
  RoleInfo,
  Rollout,
  RolloutCreate,
  RolloutPatch,
  RuleCreate,
  RulePatch,
  ScoreBucket,
  Setting,
  Storage,
  StorageDay,
  SybilEvidence,
  SybilGroup,
  SybilMember,
  SybilPair,
  Trust,
  TrustLevelCount,
  TrustThresholds,
  User,
  UserCreate,
  UserDetail,
  UserPatch,
  WatchlistCreate,
  WatchlistEntry,
  WatchlistPatch,
} from './types-admin';

export type {
  ChannelConfig,
  CreatedAPIKey,
  IncidentAnalysis,
  IncidentEntity,
  IncidentExternalStatus,
} from './types-public';

/** State of the community recompute (backend/internal/community, Status). */
export interface CommunityRecomputeStatus {
  running: boolean;
  last_run_id: string;
  last_started_at: string | null;
  last_finished_at: string | null;
  last_duration_ms: number;
  last_error: string;
  contributors: number;
  nodes: number;
  nodes_counted: number;
  needs_open: number;
  awards_granted: number;
  clickhouse: boolean;
  interval_sec: number;
  runs_completed: number;
  runs_skipped_locked: number;
}

/** GET /api/admin/v1/community/stats */
export interface CommunityStats {
  totals: {
    contributors: number;
    eligible: number;
    profiles: number;
    public_profiles: number;
    listed: number;
    hidden: number;
    flagged: number;
    community_nodes: number;
    nodes_counted: number;
    awards_active: number;
    needs_open: number;
    pledges_open: number;
  };
  /** 26 weeks, oldest first. `week` is the Monday of the week, UTC. */
  growth_per_week: { week: string; contributors: number; nodes: number }[];
  score_distribution: { from: number; to: number; count: number }[];
  recompute: CommunityRecomputeStatus;
}

/** POST /api/admin/v1/community/recompute */
export interface CommunityRecomputeStarted {
  run_id: string;
  status: CommunityRecomputeStatus;
}

/** An award row as the administration sees it, revoked ones included. */
export interface AdminAward extends AchievementAward {
  /** "automatic" or "manual". */
  origin: string;
  note: string;
  revoked_at: string | null;
  revoked_reason: string;
}

/** GET /api/admin/v1/community/contributors/{user_id}: the list row plus detail and moderation state. */
export interface AdminContributorDetail extends AdminContributor {
  leaderboard_excluded: boolean;
  moderation_reason: string;
  eligible?: boolean;
  not_eligible_reason?: string | null;
  components?: ScoreComponent[];
  nodes?: ContributorNode[];
  history?: Series[];
  all_awards?: AdminAward[];
}

/** GET /api/admin/v1/community/needs: a need with its state. */
export interface AdminCoverageNeed extends CoverageNeed {
  scope_key: string;
  /** "open" or "closed". */
  status: string;
  opened_at: string;
  closed_at: string | null;
  closed_by_node_id: string | null;
  cleared_since: string | null;
  origin: string;
}

/** GET and PATCH /api/admin/v1/community/settings. `recompute_interval_sec` is additive to the contract type. */
export type AdminCommunitySettings = CommunitySettings & { recompute_interval_sec?: number };

/** A handle nobody can choose (GET /api/admin/v1/community/reserved-handles). */
export interface ReservedHandle {
  handle: string;
  /** Why it is reserved: role, brand, route, reserved or the text of an operator. */
  reason: string;
  /** An entry of the platform (migration 0008). It cannot be released. */
  system: boolean;
}

export interface ReservedHandleCreate {
  handle: string;
  reason: string;
}

/**
 * Demo handlers of the admin API. Accounts: users, roles, API keys, audit log, platform
 * notifications and system settings. Typed after packages/api-client/src/types-admin-ops.ts and
 * registered in index.ts before the older handlers, so they win where both match.
 *
 * The rules follow backend/internal/adminapi/manage (users.go, keys.go, notifications.go,
 * channeltest.go, settings.go) and backend/internal/auth (rbac.go, apikeys.go, channels.go):
 * the same values, limits and messages. The demo session is an administrator. Changes live in
 * the memory of the world for as long as the demo runs, and every change writes an audit row.
 */

import type {
  AdminAPIKey,
  AuditLog,
  ChannelConfig,
  ChannelTestResult,
  CreatedAPIKey,
  Delivery,
  ManageChannel,
  ManageRule,
  ManageRuleFilter,
  RoleInfo,
  Setting,
  User,
  UserDetail,
} from '../types-admin-ops';
import type { AccountDeletionExecuted, PendingAccountDeletion } from '../types-additions';
import { storedRetention } from './admin-platform';
import { DEMO_LOGIN_EMAIL } from './contract';
import { DEMO_DELETION_GRACE_DAYS, queueNodeErasure } from './data-rights';
import {
  bodyObject,
  conflict,
  notFound,
  param,
  problem,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import { filterAndSort, listReply, oneOf, paginate, type ListSpec } from './lists';
import type { World } from './model';
import { DAY, HOUR, iso, MINUTE, rngFor, type Rng } from './rng';

const ADMIN = '/api/admin/v1';

// ---------------------------------------------------------------------------
// Rules of the backend
// ---------------------------------------------------------------------------

const ROLES = [
  'contributor',
  'analyst',
  'operator',
  'administrator',
  'super_administrator',
] as const;
type Role = (typeof ROLES)[number];

/** permissionMinRole of backend/internal/auth/rbac.go. */
const PERMISSION_MIN_ROLE: Record<string, Role> = {
  'me.read': 'contributor',
  'me.write': 'contributor',
  'nodes.read': 'analyst',
  'targets.read': 'analyst',
  'plans.read': 'analyst',
  'measurements.read': 'analyst',
  'incidents.read': 'analyst',
  'routing.read': 'analyst',
  'coverage.read': 'analyst',
  'system.read': 'analyst',
  'community.read': 'analyst',
  'users.read': 'analyst',
  'audit.read': 'analyst',
  'settings.read': 'analyst',
  'releases.read': 'analyst',
  'notifications.read': 'analyst',
  'apikeys.read': 'analyst',
  'enrollment.read': 'analyst',
  'views.write': 'analyst',
  'nodes.write': 'operator',
  'groups.write': 'operator',
  'targets.write': 'operator',
  'targets.review': 'operator',
  'blocklist.write': 'operator',
  'plans.write': 'operator',
  'scheduler.run': 'operator',
  'scheduler.emergency_stop': 'operator',
  'jobs.write': 'operator',
  'campaigns.write': 'operator',
  'incidents.write': 'operator',
  'routing.write': 'operator',
  'discovery.sync': 'operator',
  'reports.write': 'operator',
  'community.write': 'operator',
  'users.write': 'administrator',
  'settings.write': 'administrator',
  'policies.write': 'administrator',
  'releases.write': 'administrator',
  'enrollment.write': 'administrator',
  'apikeys.write': 'administrator',
  'notifications.write': 'administrator',
  'storage.write': 'administrator',
  'roles.write': 'super_administrator',
  'scheduler.emergency_reset': 'super_administrator',
  'keys.rotate': 'super_administrator',
  'system.update': 'super_administrator',
};

const rank = (role: string): number => ROLES.indexOf(role as Role);
const isRole = (role: string): role is Role => rank(role) >= 0;

/** CanManageUser of rbac.go, for the actor of the demo session (an administrator). */
function canManage(actor: Role, target: string): boolean {
  if (actor === 'super_administrator') return true;
  return actor === 'administrator' && rank(target) >= 0 && rank(target) < rank('administrator');
}

const USER_STATUSES = ['active', 'disabled', 'pending_verification'];
const LOCALE = /^[a-z]{2}(-[A-Z]{2})?$/;
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const KEY_SCOPES = ['read', 'explore'];
const MAX_KEYS_PER_USER = 10;
const DEFAULT_KEY_RATE = 120;
const MAX_KEY_RATE = 6000;
const BASE32 = 'abcdefghijklmnopqrstuvwxyz234567';

const ACTOR_TYPES = ['user', 'api_key', 'system', 'node'];

const CHANNEL_KINDS = ['email', 'webhook', 'discord', 'slack', 'matrix'];
const MAX_CHANNELS = 50;
const MAX_RULES = 200;
const SEVERITIES = ['informational', 'minor', 'moderate', 'major', 'critical'];
const CATEGORIES = [
  'global_internet_outage',
  'regional_internet_outage',
  'isp_outage',
  'cloud_region_outage',
  'datacenter_connectivity',
  'dns_resolver_outage',
  'authoritative_dns_issue',
  'cdn_degradation',
  'routing_anomaly',
  'ipv6_connectivity',
  'ipv4_connectivity',
  'tls_infrastructure',
  'service_outage',
  'elevated_latency',
  'packet_loss',
  'potential_bgp_hijack',
  'measurement_infrastructure',
];
const DIGESTS = ['immediate', 'hourly', 'daily'];
const DELIVERY_STATUSES = ['pending', 'sent', 'failed', 'suppressed', 'digested'];
const EVENT = /^[a-z][a-z0-9_]{0,30}\.[a-z][a-z0-9_]{0,30}$/;

const BUCKETS = ['regional', 'global_reference', 'supra_regional', 'diagnostic', 'node_to_node'];
const VIA_SCHEDULER =
  'Changed with POST /scheduler/emergency-stop and POST /scheduler/resume, which also reach the nodes.';
const VIA_STORAGE =
  'Changed with PATCH /storage/retention, which also alters the ClickHouse table TTLs.';

interface SettingDef {
  key: string;
  type: 'boolean' | 'integer' | 'object';
  description: string;
  def: unknown;
  readOnly: string;
  affectsPlans: boolean;
  check?: (value: unknown) => string;
}

function checkBool(value: unknown): string {
  return typeof value === 'boolean' ? '' : 'must be true or false';
}

function checkInt(min: number, max: number): (value: unknown) => string {
  return (value) =>
    typeof value === 'number' && Number.isInteger(value) && value >= min && value <= max
      ? ''
      : `must be an integer between ${min} and ${max}`;
}

function checkShares(value: unknown): string {
  const message =
    'must be an object with exactly the keys regional, global_reference, supra_regional, diagnostic, node_to_node and values from 0 to 1 that sum to 1';
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return message;
  const entries = value as Record<string, unknown>;
  if (Object.keys(entries).length !== BUCKETS.length) return message;
  let sum = 0;
  for (const bucket of BUCKETS) {
    const share = entries[bucket];
    if (typeof share !== 'number' || !Number.isFinite(share) || share < 0 || share > 1)
      return message;
    sum += share;
  }
  return Math.abs(sum - 1) > 0.001 ? message : '';
}

const SETTING_DEFS: SettingDef[] = [
  {
    key: 'scheduler.enabled',
    type: 'boolean',
    def: null,
    readOnly: '',
    affectsPlans: true,
    check: checkBool,
    description: 'Whether the scheduler assigns measurements.',
  },
  {
    key: 'scheduler.emergency_stop',
    type: 'boolean',
    def: null,
    readOnly: VIA_SCHEDULER,
    affectsPlans: true,
    description: 'Emergency stop: while true, no node measures.',
  },
  {
    key: 'scheduler.bucket_shares',
    type: 'object',
    def: null,
    readOnly: '',
    affectsPlans: true,
    check: checkShares,
    description: "Share of each node's budget per scheduler bucket. The values sum to 1.",
  },
  {
    key: 'scheduler.interval_sec',
    type: 'integer',
    def: null,
    readOnly: '',
    affectsPlans: true,
    check: checkInt(10, 3600),
    description: 'Seconds between scheduler runs.',
  },
  {
    key: 'enrollment.public_enabled',
    type: 'boolean',
    def: null,
    readOnly: '',
    affectsPlans: false,
    check: checkBool,
    description: 'Whether nodes can enroll without an enrollment token.',
  },
  {
    key: 'agent.heartbeat_interval_sec',
    type: 'integer',
    def: null,
    readOnly: '',
    affectsPlans: true,
    check: checkInt(10, 600),
    description: 'Seconds between heartbeats of an agent.',
  },
  {
    key: 'public.min_cell_nodes',
    type: 'integer',
    def: 3,
    readOnly: '',
    affectsPlans: false,
    check: checkInt(2, 50),
    description:
      'Smallest number of community nodes a public grid cell may show. Smaller cells are merged (docs/api/privacy-aggregation.md).',
  },
  {
    key: 'retention.raw_days',
    type: 'integer',
    def: null,
    readOnly: VIA_STORAGE,
    affectsPlans: false,
    description: 'Days raw measurements are kept.',
  },
  {
    key: 'retention.agg_1m_days',
    type: 'integer',
    def: null,
    readOnly: VIA_STORAGE,
    affectsPlans: false,
    description: 'Days the 1 minute rollup is kept.',
  },
  {
    key: 'retention.agg_5m_days',
    type: 'integer',
    def: null,
    readOnly: VIA_STORAGE,
    affectsPlans: false,
    description: 'Days the 5 minute rollup is kept.',
  },
  {
    key: 'retention.agg_1h_days',
    type: 'integer',
    def: null,
    readOnly: VIA_STORAGE,
    affectsPlans: false,
    description: 'Days the 1 hour rollup is kept.',
  },
];

// ---------------------------------------------------------------------------
// State per world
// ---------------------------------------------------------------------------

interface StoredUser extends User {
  active_sessions: number;
  owned_nodes: number;
  /** Set with deletion_scheduled_at: the account asked to be deleted. */
  deletion_requested_at?: string;
  deletion_erase?: boolean;
  nodes_paused?: number;
}

type StoredKey = AdminAPIKey;

interface StoredChannel extends ManageChannel {
  config: ChannelConfig;
  /** The answer of the channel to the next test: '' accepts the message. */
  refuses: string;
}

interface StoredSetting {
  value: unknown;
  at: string;
  by: string;
}

interface AccountState {
  actorId: string;
  users: StoredUser[];
  keys: StoredKey[];
  /** Newest first. */
  audit: AuditLog[];
  channels: StoredChannel[];
  rules: ManageRule[];
  /** Newest first. */
  deliveries: Delivery[];
  settings: Map<string, StoredSetting>;
  counter: number;
}

const states = new WeakMap<World, AccountState>();

const STAFF: [name: string, role: Role, locale: string][] = [
  ['Amara Lindqvist', 'super_administrator', 'en'],
  ['Tobias Renner', 'administrator', 'de'],
  ['Keiko Arai', 'operator', 'en'],
  ['Luca Moretti', 'operator', 'en'],
  ['Nadia Haddad', 'operator', 'en'],
  ['Jonas Vik', 'analyst', 'en'],
  ['Priya Raman', 'analyst', 'en'],
  ['Elena Sokolova', 'analyst', 'de'],
  ['Malik Osei', 'analyst', 'en'],
];

function emailOf(name: string): string {
  return `${name.toLowerCase().replace(/[^a-z]+/g, '.')}@example.org`;
}

function documentationAddress(rng: Rng): string {
  const nets = ['192.0.2', '198.51.100', '203.0.113'];
  return `${rng.pick(nets)}.${rng.int(1, 254)}`;
}

function buildUsers(world: World, actorId: string): StoredUser[] {
  const at = (ms: number) => iso(world.dayStart - ms);
  const users: StoredUser[] = [];
  users.push({
    id: actorId,
    email: DEMO_LOGIN_EMAIL,
    display_name: 'Demo Operator',
    role: 'administrator',
    status: 'active',
    locale: 'en',
    email_verified: true,
    mfa_enabled: true,
    has_password: true,
    must_change_password: false,
    locked_until: null,
    last_login_at: at(20 * MINUTE),
    created_at: at(420 * DAY),
    updated_at: at(30 * DAY),
    deletion_scheduled_at: null,
    active_sessions: 1,
    owned_nodes: 0,
  });
  STAFF.forEach(([name, role, locale], index) => {
    const rng = rngFor(world.seed, 'account-user', index);
    const invited = index === STAFF.length - 1;
    const disabled = index === 4;
    const created = rng.int(40, 700) * DAY;
    users.push({
      id: rng.uuid(),
      email: emailOf(name),
      display_name: name,
      role,
      status: disabled ? 'disabled' : 'active',
      locale,
      email_verified: !invited,
      mfa_enabled: rank(role) >= rank('administrator') || (!invited && rng.chance(0.6)),
      has_password: !invited,
      must_change_password: false,
      locked_until: index === 6 ? iso(world.dayStart + 25 * MINUTE) : null,
      last_login_at: invited ? null : at(index * 9 * HOUR + rng.int(0, 50) * MINUTE),
      created_at: invited ? at(2 * DAY) : at(created),
      updated_at: at(rng.int(1, 30) * DAY),
      deletion_scheduled_at: null,
      active_sessions: invited || disabled ? 0 : rng.int(0, 2),
      owned_nodes: 0,
    });
  });
  world.community.contributors.slice(0, 18).forEach((contributor, index) => {
    const rng = rngFor(world.seed, 'account-contributor', index);
    const unverified = index === 17;
    users.push({
      id: contributor.user_id,
      email: contributor.email,
      display_name: contributor.profile.display_name,
      role: 'contributor',
      status: unverified ? 'pending_verification' : 'active',
      locale: rng.chance(0.3) ? 'de' : 'en',
      email_verified: !unverified,
      mfa_enabled: rng.chance(0.4),
      has_password: true,
      must_change_password: false,
      locked_until: null,
      last_login_at: unverified ? null : at(rng.int(1, 400) * HOUR),
      created_at: contributor.joined_at,
      updated_at: contributor.joined_at,
      deletion_scheduled_at: null,
      active_sessions: unverified ? 0 : rng.int(0, 1),
      owned_nodes: contributor.nodes.length,
      ...pendingDeletion(world, contributor.user_id, contributor.nodes, index),
    });
  });
  return users.sort((a, b) =>
    a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : 0,
  );
}

/** Contributors 4 and 10 of the list asked to delete their accounts, 3 and 10 days ago. */
const PENDING_DELETIONS: Record<number, number> = { 4: 3, 10: 10 };

function pendingDeletion(
  world: World,
  userId: string,
  nodes: number[],
  index: number,
): Partial<StoredUser> {
  const daysAgo = PENDING_DELETIONS[index];
  if (daysAgo === undefined || userId === world.community.me.user_id) return {};
  const requested = world.dayStart - daysAgo * DAY - (index + 2) * HOUR;
  const paused = nodes.filter((entry) => {
    const status = world.nodes[entry]?.status;
    return status !== undefined && status !== 'retired' && status !== 'revoked';
  }).length;
  return {
    status: 'active',
    active_sessions: 0,
    deletion_requested_at: iso(requested),
    deletion_scheduled_at: iso(requested + DEMO_DELETION_GRACE_DAYS * DAY),
    deletion_erase: index === 4,
    nodes_paused: paused,
  };
}

function randomBase32(rng: Rng, length: number): string {
  let out = '';
  for (let i = 0; i < length; i += 1) out += BASE32.charAt(rng.int(0, 31));
  return out;
}

const KEY_SEEDS: [
  name: string,
  owner: number,
  scopes: string[],
  rate: number,
  revoked: boolean,
  expiresInDays: number | null,
][] = [
  ['Status page', 1, ['read'], 120, false, null],
  ['Research export', 6, ['read', 'explore'], 600, false, 120],
  ['Grafana', 3, ['read'], 300, false, null],
  ['Partner dashboard', 2, ['read'], 120, false, 45],
  ['Old integration', 4, ['read'], 60, true, null],
  ['CI smoke test', 7, ['read'], 30, false, 14],
];

function buildKeys(world: World, users: StoredUser[], actorId: string): StoredKey[] {
  const staff = users.filter((user) => user.role !== 'contributor' && user.id !== actorId);
  const keys = KEY_SEEDS.map(([name, owner, scopes, rate, revoked, expires], index): StoredKey => {
    const rng = rngFor(world.seed, 'account-key', index);
    const user = staff[owner % staff.length];
    const created = world.dayStart - rng.int(20, 380) * DAY;
    return {
      id: rng.uuid(),
      user_id: user?.id ?? null,
      owner_email: user?.email ?? null,
      name,
      prefix: randomBase32(rng, 8),
      scopes,
      rate_limit_per_min: rate,
      last_used_at: revoked
        ? iso(world.dayStart - 80 * DAY)
        : index === 5
          ? null
          : iso(world.dayStart - rng.int(1, 600) * MINUTE),
      expires_at: expires === null ? null : iso(world.dayStart + expires * DAY),
      revoked_at: revoked ? iso(world.dayStart - 75 * DAY) : null,
      created_at: iso(created),
    };
  });
  return keys.sort((a, b) => (a.created_at < b.created_at ? 1 : -1));
}

const CHANNEL_SEEDS: [
  name: string,
  kind: string,
  config: ChannelConfig,
  enabled: boolean,
  verified: boolean,
  lastError: string,
][] = [
  ['Operations mailbox', 'email', { address: 'ops@example.org' }, true, true, ''],
  [
    'On-call webhook',
    'webhook',
    { url: 'https://hooks.example.org/in/oncall', secret: 'demo-signing-secret-0001' },
    true,
    true,
    '',
  ],
  [
    'Team chat',
    'matrix',
    {
      homeserver: 'https://matrix.example.org',
      room_id: '!ops:example.org',
      access_token: 'demo-token',
    },
    true,
    false,
    '',
  ],
  [
    'Old pager',
    'slack',
    { url: 'https://hooks.slack.example.org/services/old' },
    false,
    true,
    'HTTP 410 from hooks.slack.example.org',
  ],
];

function summary(kind: string, config: ChannelConfig): string {
  if (kind === 'email') return config.address ?? '';
  if (kind === 'matrix') {
    try {
      return `${config.room_id ?? ''} on ${new URL(config.homeserver ?? '').host}`;
    } catch {
      return config.room_id ?? '';
    }
  }
  try {
    return new URL(config.url ?? '').host;
  } catch {
    return '';
  }
}

function buildChannels(world: World): StoredChannel[] {
  return CHANNEL_SEEDS.map(([name, kind, config, enabled, verified, lastError], index) => {
    const rng = rngFor(world.seed, 'account-channel', index);
    const created = iso(world.dayStart - rng.int(60, 300) * DAY);
    return {
      id: rng.uuid(),
      name,
      kind,
      config,
      config_summary: summary(kind, config),
      config_readable: true,
      enabled,
      verified_at: verified ? created : null,
      last_success_at: verified ? iso(world.dayStart - (index * 5 + 2) * HOUR) : null,
      last_error: lastError,
      created_at: created,
      updated_at: created,
      refuses: index === 3 ? 'notify: test message: HTTP 410 from hooks.slack.example.org' : '',
    };
  }).sort((a, b) => a.name.localeCompare(b.name));
}

const EMPTY_FILTER: ManageRuleFilter = {
  events: [],
  categories: [],
  countries: [],
  asns: [],
  providers: [],
};

const RULE_SEEDS: [
  name: string,
  channel: string,
  filter: Partial<ManageRuleFilter>,
  cooldown: number,
  digest: string,
  enabled: boolean,
][] = [
  [
    'Major incidents',
    'On-call webhook',
    { events: ['incident.created', 'incident.updated'], min_severity: 'major' },
    900,
    'immediate',
    true,
  ],
  [
    'Platform problems',
    'On-call webhook',
    { events: ['platform.problem', 'platform.problem.resolved', 'node.quarantined'] },
    1800,
    'immediate',
    true,
  ],
  [
    'Daily summary',
    'Operations mailbox',
    { events: ['incident.created', 'incident.resolved'] },
    900,
    'daily',
    true,
  ],
  [
    'New reports',
    'Operations mailbox',
    { events: ['report.created'] },
    60,
    'immediate',
    true,
  ],
  [
    'Routing on the watchlist',
    'Team chat',
    { events: ['routing.anomaly'], categories: ['routing_anomaly', 'potential_bgp_hijack'] },
    600,
    'immediate',
    true,
  ],
  [
    'DNS in Germany',
    'Operations mailbox',
    { categories: ['dns_resolver_outage', 'authoritative_dns_issue'], countries: ['DE'] },
    3600,
    'hourly',
    false,
  ],
];

function buildRules(world: World, channels: StoredChannel[]): ManageRule[] {
  return RULE_SEEDS.map(([name, channel, filter, cooldown, digest, enabled], index) => {
    const rng = rngFor(world.seed, 'account-rule', index);
    const created = iso(world.dayStart - rng.int(10, 200) * DAY);
    return {
      id: rng.uuid(),
      channel_id: channels.find((entry) => entry.name === channel)?.id ?? '',
      name,
      enabled,
      filter: { ...EMPTY_FILTER, ...filter },
      cooldown_sec: cooldown,
      digest,
      created_at: created,
      updated_at: created,
    };
  }).sort((a, b) => a.name.localeCompare(b.name));
}

function buildDeliveries(world: World, channels: StoredChannel[], rules: ManageRule[]): Delivery[] {
  const out: Delivery[] = [];
  const incidents = world.incidents;
  for (let index = 0; index < 60; index += 1) {
    const rng = rngFor(world.seed, 'account-delivery', index);
    const rule = rules[index % rules.length];
    if (!rule) break;
    const channel = channels.find((entry) => entry.id === rule.channel_id);
    if (!channel) continue;
    const created = world.dayStart - (index * 97 + rng.int(0, 60)) * MINUTE;
    const event =
      rule.filter.events[index % Math.max(1, rule.filter.events.length)] ?? 'incident.created';
    const incident = incidents.length > 0 ? incidents[index % incidents.length] : undefined;
    let status = 'sent';
    if (!channel.enabled) status = 'suppressed';
    else if (rule.digest !== 'immediate') status = 'digested';
    else if (index === 2 || index === 17) status = 'failed';
    else if (index === 0) status = 'pending';
    const subject =
      event.startsWith('incident.') && incident
        ? `${event === 'incident.resolved' ? 'Resolved' : event === 'incident.updated' ? 'Updated' : 'New'}: ${incident.summary.title}`
        : event === 'routing.anomaly'
          ? 'Routing anomaly on a watched prefix'
          : event === 'node.quarantined'
            ? 'A node was quarantined'
            : event === 'report.created'
              ? 'New report, opt-out: 192.0.2.0/24'
              : 'Platform problem: ingestion lag above threshold';
    out.push({
      id: rng.uuid(),
      rule_id: rule.id,
      channel_id: channel.id,
      event_type: event,
      subject,
      status,
      attempts: status === 'failed' ? 5 : status === 'pending' ? 1 : status === 'sent' ? 1 : 0,
      next_attempt_at: status === 'pending' ? iso(world.dayStart + 2 * MINUTE) : null,
      error:
        status === 'failed'
          ? 'HTTP 503 from hooks.example.org'
          : status === 'pending'
            ? 'timeout after 10s'
            : '',
      created_at: iso(created),
      sent_at: status === 'sent' ? iso(created + rng.int(1, 20) * 1000) : null,
    });
  }
  return out;
}

const AUDIT_SEEDS: [action: string, entityType: string][] = [
  ['auth.login', 'user'],
  ['auth.login', 'user'],
  ['auth.logout', 'user'],
  ['auth.login_failed', 'user'],
  ['node.pause', 'node'],
  ['node.resume', 'node'],
  ['node.quarantine', 'node'],
  ['target.update', 'target'],
  ['plan.update', 'plan'],
  ['incident.status', 'incident'],
  ['incident.note', 'incident'],
  ['report.update', 'abuse_report'],
  ['settings.update', 'system_settings'],
  ['enrollment_token.create', 'enrollment_token'],
  ['saved_view.create', 'saved_view'],
  ['scheduler.run', 'scheduler_run'],
  ['api_key.create', 'api_key'],
  ['notification_rule.update', 'notification_rule'],
  ['user.update', 'user'],
];

function buildAudit(world: World, users: StoredUser[]): AuditLog[] {
  const staff = users.filter((user) => user.role !== 'contributor' && user.has_password);
  const out: AuditLog[] = [];
  for (let index = 0; index < 160; index += 1) {
    const rng = rngFor(world.seed, 'account-audit', index);
    const at = iso(world.dayStart - (index * 41 + rng.int(0, 35)) * MINUTE);
    if (index % 9 === 4) {
      out.push({
        id: rng.uuid(),
        at,
        actor_type: 'system',
        actor_id: null,
        actor_label: 'system',
        action: 'scheduler.run',
        entity_type: 'scheduler_run',
        entity_id: rng.uuid(),
        ip: null,
        details: { trigger: 'interval' },
      });
      continue;
    }
    const [action, entityType] = rng.pick(AUDIT_SEEDS);
    const actor = rng.pick(staff);
    if (!actor) continue;
    const node = world.nodes[rng.int(0, Math.max(0, world.nodes.length - 1))];
    const target = world.targets[rng.int(0, Math.max(0, world.targets.length - 1))];
    const incident = world.incidents[rng.int(0, Math.max(0, world.incidents.length - 1))];
    let entityId = rng.uuid();
    let details: Record<string, unknown> = {};
    if (entityType === 'user') entityId = actor.id;
    if (entityType === 'node' && node) entityId = node.id;
    if (entityType === 'target' && target) {
      entityId = target.admin.id;
      details = { review_status: { before: 'pending', after: 'approved' } };
    }
    if (entityType === 'incident' && incident) {
      entityId = incident.summary.id;
      if (action === 'incident.status')
        details = { status: { before: 'investigating', after: 'identified' } };
    }
    if (entityType === 'system_settings') {
      entityId = '';
      details = { 'scheduler.interval_sec': { before: 60, after: 30 } };
    }
    if (action.startsWith('node.'))
      details = {
        reason: rng.pick(['Maintenance at the host', 'Clock drift', 'Suspicious results']),
      };
    if (action === 'auth.login_failed') details = { reason: 'wrong_password' };
    if (action === 'user.update') details = { locale: { before: 'en', after: 'de' } };
    if (action === 'api_key.create')
      details = { name: 'Grafana', scopes: ['read'], rate_limit_per_min: 300 };
    if (action === 'notification_rule.update') details = { fields: ['cooldown_sec'] };
    out.push({
      id: rng.uuid(),
      at,
      actor_type: 'user',
      actor_id: actor.id,
      actor_label: actor.email,
      action,
      entity_type: entityType,
      entity_id: entityId,
      ip: documentationAddress(rng),
      details,
    });
  }
  return out;
}

function buildSettings(world: World, actorId: string): Map<string, StoredSetting> {
  const at = (days: number) => iso(world.dayStart - days * DAY);
  return new Map<string, StoredSetting>([
    ['scheduler.enabled', { value: true, at: at(200), by: actorId }],
    ['scheduler.emergency_stop', { value: false, at: at(200), by: actorId }],
    ['scheduler.interval_sec', { value: 60, at: at(40), by: actorId }],
    [
      'scheduler.bucket_shares',
      {
        value: {
          regional: 0.45,
          global_reference: 0.2,
          supra_regional: 0.15,
          diagnostic: 0.1,
          node_to_node: 0.1,
        },
        at: at(21),
        by: actorId,
      },
    ],
    ['agent.heartbeat_interval_sec', { value: 30, at: at(90), by: actorId }],
    ['enrollment.public_enabled', { value: true, at: at(120), by: actorId }],
  ]);
}

function stateOf(world: World): AccountState {
  let current = states.get(world);
  if (!current) {
    const actorId = rngFor(world.seed, 'operator').uuid();
    const users = buildUsers(world, actorId);
    const channels = buildChannels(world);
    const rules = buildRules(world, channels);
    current = {
      actorId,
      users,
      keys: buildKeys(world, users, actorId),
      audit: buildAudit(world, users),
      channels,
      rules,
      deliveries: buildDeliveries(world, channels, rules),
      settings: buildSettings(world, actorId),
      counter: 0,
    };
    states.set(world, current);
  }
  return current;
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

const ACTOR_ROLE: Role = 'administrator';

function forbidden(detail: string): Error {
  return problem(403, 'forbidden', 'Not allowed', detail);
}

function nextRng(ctx: Ctx, s: AccountState, what: string): Rng {
  s.counter += 1;
  return rngFor(ctx.world.seed, `account-${what}`, 1000 + s.counter);
}

function audit(
  ctx: Ctx,
  s: AccountState,
  action: string,
  entityType: string,
  entityId: string,
  details: Record<string, unknown>,
): void {
  const rng = nextRng(ctx, s, 'audit-write');
  s.audit.unshift({
    id: rng.uuid(),
    at: iso(ctx.now),
    actor_type: 'user',
    actor_id: s.actorId,
    actor_label: DEMO_LOGIN_EMAIL,
    action,
    entity_type: entityType,
    entity_id: entityId,
    ip: '203.0.113.10',
    details,
  });
}

/** cleanText of manage.go: trimmed, within the length, no control characters. */
function text(body: Record<string, unknown>, field: string, min: number, max: number): string {
  const value = body[field];
  const trimmed = typeof value === 'string' ? value.trim() : '';
  if (
    (value !== undefined && typeof value !== 'string') ||
    trimmed.length < min ||
    trimmed.length > max ||
    [...trimmed].some((char) => char.charCodeAt(0) < 0x20)
  ) {
    throw validation(
      [{ field, message: `must have ${min} to ${max} characters` }],
      'A field is not valid.',
    );
  }
  return trimmed;
}

function has(body: Record<string, unknown>, field: string): boolean {
  return body[field] !== undefined && body[field] !== null;
}

function publicUser(user: StoredUser): User {
  const {
    active_sessions: _sessions,
    owned_nodes: _nodes,
    deletion_requested_at: _requested,
    deletion_erase: _erase,
    nodes_paused: _paused,
    ...rest
  } = user;
  return rest;
}

function publicChannel(channel: StoredChannel): ManageChannel {
  const { config: _config, refuses: _refuses, ...rest } = channel;
  return rest;
}

function publicKey(key: StoredKey): AdminAPIKey {
  return {
    id: key.id,
    user_id: key.user_id,
    owner_email: key.owner_email,
    name: key.name,
    prefix: key.prefix,
    scopes: key.scopes,
    rate_limit_per_min: key.rate_limit_per_min,
    last_used_at: key.last_used_at,
    expires_at: key.expires_at,
    revoked_at: key.revoked_at,
    created_at: key.created_at,
  };
}

// ---------------------------------------------------------------------------
// Users and roles
// ---------------------------------------------------------------------------

function findUser(s: AccountState, id: string): StoredUser {
  const user = UUID.test(id) ? s.users.find((entry) => entry.id === id) : undefined;
  if (!user) throw notFound('User not found.');
  return user;
}

// The sort whitelists of the server (backend/internal/adminapi/manage).
export const USER_SORT = ['email', 'display_name', 'role', 'status', 'last_login_at', 'created_at', 'updated_at'];
export const API_KEY_SORT = [
  'name',
  'prefix',
  'owner_email',
  'rate_limit_per_min',
  'last_used_at',
  'expires_at',
  'revoked_at',
  'created_at',
];
export const AUDIT_SORT = ['at', 'actor_type', 'actor_label', 'action', 'entity_type', 'entity_id'];
export const DELIVERY_SORT = ['created_at', 'sent_at', 'status', 'event_type', 'subject', 'attempts'];

const KEY_LIST: ListSpec<StoredKey> = { sortable: API_KEY_SORT, defaultSort: '-created_at' };
const AUDIT_LIST: ListSpec<AuditLog> = { sortable: AUDIT_SORT, defaultSort: '-at' };
const DELIVERY_LIST: ListSpec<Delivery> = { sortable: DELIVERY_SORT, defaultSort: '-created_at' };

function listUsers(ctx: Ctx): Reply<User[]> {
  const s = stateOf(ctx.world);
  const roles = ctx.query.list('role');
  if (roles?.some((role) => !isRole(role)))
    throw validation([{ field: 'role', message: `must be one of: ${ROLES.join(', ')}` }]);
  const statuses = ctx.query.list('status');
  if (statuses?.some((status) => !USER_STATUSES.includes(status))) {
    throw validation([{ field: 'status', message: `must be one of: ${USER_STATUSES.join(', ')}` }]);
  }
  const reply = listReply(s.users, ctx.query, {
    filters: {
      role: (user, values) => oneOf(user.role, values),
      status: (user, values) => oneOf(user.status, values),
    },
    search: (user) => [user.email, user.display_name],
    sortable: USER_SORT,
    defaultSort: '-created_at',
  });
  return { ...reply, data: reply.data.map(publicUser) };
}

function getUser(ctx: Ctx): Reply<UserDetail> {
  const s = stateOf(ctx.world);
  const user = findUser(s, param(ctx, 'id'));
  const keys = s.keys.filter(
    (key) =>
      key.user_id === user.id &&
      key.revoked_at === null &&
      (key.expires_at === null || Date.parse(key.expires_at) > ctx.now),
  ).length;
  return {
    data: {
      ...publicUser(user),
      active_sessions: user.active_sessions,
      api_keys: keys,
      owned_nodes: user.owned_nodes,
    },
  };
}

function inviteUser(ctx: Ctx): Reply<User> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const role = typeof body.role === 'string' ? body.role : '';
  if (!isRole(role))
    throw validation(
      [{ field: 'role', message: 'must be a known role' }],
      'The role is not valid.',
    );
  if (!canManage(ACTOR_ROLE, role))
    throw forbidden(`Your role may not create an account with the role ${role}.`);
  const name = text(body, 'display_name', 0, 80);
  const locale = typeof body.locale === 'string' && body.locale !== '' ? body.locale : 'en';
  if (!LOCALE.test(locale))
    throw validation(
      [{ field: 'locale', message: 'must look like en or de-DE' }],
      'The locale is not valid.',
    );
  const email = typeof body.email === 'string' ? body.email.trim().toLowerCase() : '';
  if (!EMAIL.test(email) || email.length > 254) {
    throw validation(
      [{ field: 'email', message: 'must be an email address' }],
      'The email address is not valid.',
    );
  }
  if (s.users.some((user) => user.email === email))
    throw conflict('An account with this email address exists already.');
  const rng = nextRng(ctx, s, 'invite');
  const now = iso(ctx.now);
  const user: StoredUser = {
    id: rng.uuid(),
    email,
    display_name: name,
    role,
    status: 'active',
    locale,
    email_verified: false,
    mfa_enabled: false,
    has_password: false,
    must_change_password: false,
    locked_until: null,
    last_login_at: null,
    created_at: now,
    updated_at: now,
    deletion_scheduled_at: null,
    active_sessions: 0,
    owned_nodes: 0,
  };
  s.users.unshift(user);
  audit(ctx, s, 'user.create', 'user', user.id, { role, locale, invited: true });
  return { data: publicUser(user) };
}

/** lockTarget of users.go: the account exists and the actor may manage its role. */
function manageable(s: AccountState, id: string): StoredUser {
  const user = findUser(s, id);
  if (!canManage(ACTOR_ROLE, user.role))
    throw forbidden(`Your role may not manage an account with the role ${user.role}.`);
  return user;
}

function patchUser(ctx: Ctx): Reply<User> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const id = param(ctx, 'id');
  const own = id === s.actorId;
  const user = own ? findUser(s, id) : manageable(s, id);
  const fields = ['display_name', 'locale', 'role', 'status'].filter((field) => has(body, field));
  if (fields.length === 0) throw validation([], 'Nothing to change.');
  const before: Record<string, unknown> = {};
  const after: Record<string, unknown> = {};
  const next = { ...user };
  if (has(body, 'display_name')) next.display_name = text(body, 'display_name', 0, 80);
  if (has(body, 'locale')) {
    const locale = String(body.locale);
    if (!LOCALE.test(locale))
      throw validation(
        [{ field: 'locale', message: 'must look like en or de-DE' }],
        'The locale is not valid.',
      );
    next.locale = locale;
  }
  if (has(body, 'role')) {
    const role = String(body.role);
    if (!isRole(role))
      throw validation(
        [{ field: 'role', message: 'must be a known role' }],
        'The role is not valid.',
      );
    if (own) throw forbidden('You cannot change your own role.');
    if (!canManage(ACTOR_ROLE, role)) throw forbidden(`Your role may not assign the role ${role}.`);
    next.role = role;
  }
  if (has(body, 'status')) {
    const status = String(body.status);
    if (status !== 'active' && status !== 'disabled') {
      throw validation(
        [{ field: 'status', message: 'must be active or disabled' }],
        'The status is not valid.',
      );
    }
    if (own) throw forbidden('You cannot change your own status.');
    next.status = status;
    if (status === 'disabled') next.active_sessions = 0;
  }
  for (const field of fields) {
    const key = field as keyof User;
    if (user[key] !== next[key]) {
      before[field] = user[key];
      after[field] = next[key];
    }
  }
  if (Object.keys(after).length > 0) {
    next.updated_at = iso(ctx.now);
    Object.assign(user, next);
    const details: Record<string, unknown> = {};
    for (const field of Object.keys(after))
      details[field] = { before: before[field], after: after[field] };
    audit(ctx, s, 'user.update', 'user', user.id, details);
  }
  return { data: publicUser(user) };
}

/** onOther of users.go: a mutation on an account other than the actor's own. */
function onOther(
  ctx: Ctx,
  action: string,
  change: (user: StoredUser, s: AccountState) => void,
): Reply<undefined> {
  const s = stateOf(ctx.world);
  const user = manageable(s, param(ctx, 'id'));
  if (user.id === s.actorId) throw forbidden('Use your own account settings for this.');
  change(user, s);
  audit(ctx, s, action, 'user', user.id, { role: user.role });
  return { data: undefined };
}

function resetMfa(ctx: Ctx): Reply<undefined> {
  return onOther(ctx, 'user.mfa_reset', (user) => {
    user.mfa_enabled = false;
    user.active_sessions = 0;
    user.updated_at = iso(ctx.now);
  });
}

function revokeSessions(ctx: Ctx): Reply<undefined> {
  return onOther(ctx, 'user.sessions_revoked', (user) => {
    user.active_sessions = 0;
  });
}

function sendReset(ctx: Ctx): Reply<undefined> {
  return onOther(ctx, 'user.password_reset_sent', (user) => {
    if (user.status === 'disabled') throw conflict('The account is disabled.');
  });
}

function deleteUser(ctx: Ctx): Reply<undefined> {
  return onOther(ctx, 'user.delete', (user, s) => {
    if (user.owned_nodes > 0)
      throw conflict(
        'The account owns nodes that are still in service. Retire or revoke them first.',
      );
    s.users = s.users.filter((entry) => entry.id !== user.id);
    if (user.role === 'contributor') {
      for (const row of s.audit) if (row.actor_id === user.id) row.actor_label = 'deleted user';
    }
  });
}

// ---------------------------------------------------------------------------
// Scheduled account deletions (manage/datarights.go)
// ---------------------------------------------------------------------------

function pendingUser(s: AccountState, id: string): StoredUser {
  const user = UUID.test(id) ? s.users.find((entry) => entry.id === id) : undefined;
  if (!user || user.deletion_scheduled_at === null || user.deletion_requested_at === undefined) {
    throw notFound('Account deletion not found.');
  }
  return user;
}

function listDeletions(ctx: Ctx): Reply<PendingAccountDeletion[]> {
  const rows = stateOf(ctx.world)
    .users.filter((user) => user.deletion_scheduled_at !== null && user.deletion_requested_at !== undefined)
    .map((user) => ({
      user_id: user.id,
      email: user.email,
      display_name: user.display_name,
      requested_at: user.deletion_requested_at ?? '',
      scheduled_at: user.deletion_scheduled_at ?? '',
      erase_measurements: user.deletion_erase === true,
      nodes_paused: user.nodes_paused ?? 0,
      owned_nodes: user.owned_nodes,
    }))
    .sort((a, b) => (a.scheduled_at < b.scheduled_at ? -1 : a.scheduled_at > b.scheduled_at ? 1 : 0));
  return { data: rows };
}

/** The paused nodes measure again and the user gets a mail. */
function cancelDeletion(ctx: Ctx): Reply<undefined> {
  const s = stateOf(ctx.world);
  const user = pendingUser(s, param(ctx, 'id'));
  user.deletion_scheduled_at = null;
  delete user.deletion_requested_at;
  delete user.deletion_erase;
  delete user.nodes_paused;
  user.updated_at = iso(ctx.now);
  audit(ctx, s, 'account.deletion_cancelled', 'user', user.id, { by: 'admin' });
  return { data: undefined };
}

/** DeleteAccount now: organizations released, nodes retired, the audit rows lose the address. */
function executeDeletion(ctx: Ctx): Reply<AccountDeletionExecuted> {
  const s = stateOf(ctx.world);
  const user = pendingUser(s, param(ctx, 'id'));
  const owned = ctx.world.nodes.filter((node) => node.owner?.id === user.id);
  const retired = user.nodes_paused ?? 0;
  const erasures = user.deletion_erase === true
    ? owned.map((node) => queueNodeErasure(ctx, node, 'account_deletion', null)).length
    : 0;
  s.users = s.users.filter((entry) => entry.id !== user.id);
  for (const row of s.audit) if (row.actor_id === user.id) row.actor_label = 'deleted user';
  audit(ctx, s, 'account.delete', 'user', user.id, { by: 'admin', erase_measurements: user.deletion_erase === true });
  return {
    data: {
      nodes_detached: Math.max(0, user.owned_nodes - retired),
      nodes_retired: retired,
      organizations_deleted: 0,
      enrollments_revoked: 0,
      measurement_erasures: erasures,
    },
  };
}

function listRoles(): Reply<RoleInfo[]> {
  return {
    data: ROLES.map((role) => ({
      role,
      rank: rank(role),
      requires_mfa: rank(role) >= rank('administrator'),
      permissions: Object.entries(PERMISSION_MIN_ROLE)
        .filter(([, min]) => rank(role) >= rank(min))
        .map(([permission]) => permission)
        .sort(),
    })),
  };
}

// ---------------------------------------------------------------------------
// API keys
// ---------------------------------------------------------------------------

function listKeys(ctx: Ctx): Reply<AdminAPIKey[]> {
  const s = stateOf(ctx.world);
  const user = ctx.query.text('user');
  if (user !== null && !UUID.test(user))
    throw validation([{ field: 'user', message: 'must be a UUID' }]);
  const revoked = ctx.query.bool('revoked');
  let keys = s.keys;
  if (user !== null) keys = keys.filter((key) => key.user_id === user);
  if (revoked !== null) keys = keys.filter((key) => (key.revoked_at !== null) === revoked);
  const page = paginate(filterAndSort(keys, ctx.query, KEY_LIST), ctx.query);
  return { data: page.data.map(publicKey), page: { ...page.page, total: null } };
}

function mintKey(
  ctx: Ctx,
  s: AccountState,
  owner: StoredUser,
  input: { name: string; scopes: string[]; rate: number; expires: string | null },
): CreatedAPIKey {
  const active = s.keys.filter(
    (key) =>
      key.user_id === owner.id &&
      key.revoked_at === null &&
      (key.expires_at === null || Date.parse(key.expires_at) > ctx.now),
  ).length;
  if (active >= MAX_KEYS_PER_USER) {
    throw conflict(
      `An account can have at most ${MAX_KEYS_PER_USER} active API keys. Revoke one first.`,
    );
  }
  const rng = nextRng(ctx, s, 'key');
  const prefix = randomBase32(rng, 8);
  const key: StoredKey = {
    id: rng.uuid(),
    user_id: owner.id,
    owner_email: owner.email,
    name: input.name,
    prefix,
    scopes: input.scopes,
    rate_limit_per_min: input.rate,
    last_used_at: null,
    expires_at: input.expires,
    revoked_at: null,
    created_at: iso(ctx.now),
  };
  s.keys.unshift(key);
  const { owner_email: _owner, ...rest } = publicKey(key);
  return { ...rest, key: `np_${prefix}_${randomBase32(rng, 32)}` };
}

function createKey(ctx: Ctx): Reply<CreatedAPIKey> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const userId = typeof body.user_id === 'string' ? body.user_id : '';
  if (userId === '')
    throw validation(
      [{ field: 'user_id', message: 'must be the ID of an account' }],
      'The key needs an owner.',
    );
  const owner = UUID.test(userId) ? s.users.find((user) => user.id === userId) : undefined;
  if (!owner)
    throw validation(
      [{ field: 'user_id', message: 'must be the ID of an account' }],
      'The account does not exist.',
    );
  if (owner.status !== 'active') throw conflict('The account is not active.');
  const name = typeof body.name === 'string' ? body.name.trim() : '';
  if (name.length < 1 || name.length > 80) {
    throw validation(
      [{ field: 'name', message: 'must have 1 to 80 characters' }],
      'The key needs a name.',
    );
  }
  let scopes = Array.isArray(body.scopes)
    ? body.scopes.filter((scope): scope is string => typeof scope === 'string')
    : [];
  if (scopes.some((scope) => !KEY_SCOPES.includes(scope))) {
    throw validation(
      [{ field: 'scopes', message: `must be a subset of: ${KEY_SCOPES.join(', ')}` }],
      'Unknown scope.',
    );
  }
  if (scopes.length === 0) scopes = ['read'];
  let rate = typeof body.rate_limit_per_min === 'number' ? body.rate_limit_per_min : 0;
  if (rate === 0) rate = DEFAULT_KEY_RATE;
  if (!Number.isInteger(rate) || rate < 1 || rate > MAX_KEY_RATE) {
    throw validation(
      [{ field: 'rate_limit_per_min', message: `must be between 1 and ${MAX_KEY_RATE}` }],
      'The rate limit is out of range.',
    );
  }
  let expires: string | null = null;
  if (typeof body.expires_at === 'string' && body.expires_at !== '') {
    const at = Date.parse(body.expires_at);
    if (!Number.isFinite(at))
      throw validation([{ field: 'expires_at', message: 'must be an RFC 3339 timestamp' }]);
    if (at <= ctx.now)
      throw validation(
        [{ field: 'expires_at', message: 'must be in the future' }],
        'The expiry lies in the past.',
      );
    expires = iso(at);
  }
  const created = mintKey(ctx, s, owner, { name, scopes: [...new Set(scopes)], rate, expires });
  audit(ctx, s, 'api_key.create', 'api_key', created.id, {
    name,
    prefix: created.prefix,
    scopes: created.scopes,
    rate_limit_per_min: rate,
    user_id: owner.id,
  });
  return { data: created };
}

function findKey(s: AccountState, id: string): StoredKey {
  const key = UUID.test(id) ? s.keys.find((entry) => entry.id === id) : undefined;
  if (!key) throw notFound('API key not found.');
  return key;
}

function rotateKey(ctx: Ctx): Reply<CreatedAPIKey> {
  const s = stateOf(ctx.world);
  const old = findKey(s, param(ctx, 'id'));
  if (old.revoked_at !== null) throw notFound('API key not found.');
  if (old.expires_at !== null && Date.parse(old.expires_at) <= ctx.now) {
    throw conflict('The key has expired. Create a new key instead of rotating it.');
  }
  const owner = s.users.find((user) => user.id === old.user_id);
  if (!owner) throw notFound('API key not found.');
  old.revoked_at = iso(ctx.now);
  const created = mintKey(ctx, s, owner, {
    name: old.name,
    scopes: old.scopes,
    rate: old.rate_limit_per_min,
    expires: old.expires_at,
  });
  audit(ctx, s, 'api_key.rotate', 'api_key', created.id, {
    name: old.name,
    prefix: created.prefix,
    replaces: old.prefix,
  });
  return { data: created };
}

function revokeKey(ctx: Ctx): Reply<undefined> {
  const s = stateOf(ctx.world);
  const key = findKey(s, param(ctx, 'id'));
  if (key.revoked_at !== null) throw notFound('API key not found.');
  key.revoked_at = iso(ctx.now);
  audit(ctx, s, 'api_key.revoke', 'api_key', key.id, { name: key.name, prefix: key.prefix });
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Audit log
// ---------------------------------------------------------------------------

function listAudit(ctx: Ctx): Reply<AuditLog[]> {
  const s = stateOf(ctx.world);
  const q = ctx.query;
  const actor = q.text('actor');
  if (actor !== null && !UUID.test(actor))
    throw validation([{ field: 'actor', message: 'must be a UUID' }]);
  const actorTypes = q.list('actor_type');
  if (actorTypes?.some((type) => !ACTOR_TYPES.includes(type))) {
    throw validation([
      { field: 'actor_type', message: `must be one of: ${ACTOR_TYPES.join(', ')}` },
    ]);
  }
  const ip = q.text('ip');
  if (ip !== null && !/^[0-9a-fA-F:.]+$/.test(ip))
    throw validation([{ field: 'ip', message: 'must be an IP address' }]);
  const action = q.text('action')?.toLowerCase() ?? null;
  const entityType = q.text('entity_type');
  const entityId = q.text('entity_id');
  const from = q.time('from');
  const to = q.time('to');
  const term = q.text('q')?.toLowerCase() ?? null;
  const rows = s.audit.filter((row) => {
    if (actor !== null && row.actor_id !== actor) return false;
    if (actorTypes && !actorTypes.includes(row.actor_type)) return false;
    if (action !== null && !row.action.startsWith(action)) return false;
    if (entityType !== null && row.entity_type !== entityType) return false;
    if (entityId !== null && row.entity_id !== entityId) return false;
    if (ip !== null && row.ip !== ip) return false;
    const at = Date.parse(row.at);
    if (from !== null && at < from) return false;
    if (to !== null && at >= to) return false;
    if (term !== null) {
      const haystack = `${row.actor_label} ${row.action} ${row.entity_id}`.toLowerCase();
      if (!haystack.includes(term)) return false;
    }
    return true;
  });
  const page = paginate(filterAndSort(rows, q, AUDIT_LIST), q);
  return { data: page.data, page: { ...page.page, total: null } };
}

// ---------------------------------------------------------------------------
// Notifications
// ---------------------------------------------------------------------------

function httpsUrl(
  field: string,
  value: unknown,
  fields: { field: string; message: string }[],
): string {
  const raw = typeof value === 'string' ? value.trim() : '';
  try {
    const url = new URL(raw);
    if (url.protocol !== 'https:' || url.host === '' || raw.length > 2000)
      throw new Error('not https');
    return raw;
  } catch {
    fields.push({ field, message: 'Must be an https URL.' });
    return '';
  }
}

/** ValidateChannelConfig of backend/internal/auth. */
/** keep: the stored config of a changed channel. An empty secret or token keeps its value. */
function channelConfig(kind: string, value: unknown, keep?: ChannelConfig): ChannelConfig {
  if (!CHANNEL_KINDS.includes(kind)) {
    throw validation(
      [{ field: 'kind', message: `Must be one of ${CHANNEL_KINDS.join(', ')}.` }],
      'Unknown channel kind.',
    );
  }
  const config =
    typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : {};
  const fields: { field: string; message: string }[] = [];
  const out: ChannelConfig = {};
  if (kind === 'email') {
    const address = typeof config.address === 'string' ? config.address.trim() : '';
    if (!EMAIL.test(address) || address.length > 254)
      fields.push({ field: 'config.address', message: 'Must be an email address.' });
    else out.address = address.toLowerCase();
  } else if (kind === 'matrix') {
    out.homeserver = httpsUrl('config.homeserver', config.homeserver, fields);
    out.room_id = typeof config.room_id === 'string' ? config.room_id.trim() : '';
    if (!out.room_id.startsWith('!') || !out.room_id.includes(':') || out.room_id.length > 255) {
      fields.push({
        field: 'config.room_id',
        message: 'Must be a room ID of the form !id:server.',
      });
    }
    out.access_token = typeof config.access_token === 'string' ? config.access_token.trim() : '';
    if (out.access_token === '' && keep?.access_token) out.access_token = keep.access_token;
    if (
      out.access_token === '' ||
      out.access_token.length > 2000 ||
      /[\r\n ]/.test(out.access_token)
    ) {
      fields.push({ field: 'config.access_token', message: 'Is required.' });
    }
  } else {
    out.url = httpsUrl('config.url', config.url, fields);
    if (kind === 'webhook') {
      let secret = typeof config.secret === 'string' ? config.secret : '';
      if (secret === '' && keep?.secret) secret = keep.secret;
      if (secret.length < 16 || secret.length > 256 || /[\r\n]/.test(secret)) {
        fields.push({
          field: 'config.secret',
          message: 'Must have 16 to 256 characters on one line.',
        });
      }
      out.secret = secret;
    }
  }
  if (fields.length > 0) throw validation(fields, 'The channel configuration is not valid.');
  return out;
}

function findChannel(s: AccountState, id: string): StoredChannel {
  const channel = UUID.test(id) ? s.channels.find((entry) => entry.id === id) : undefined;
  if (!channel) throw notFound('Channel not found.');
  return channel;
}

function sortChannels(s: AccountState): void {
  s.channels.sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

function listChannels(ctx: Ctx): Reply<ManageChannel[]> {
  return { data: stateOf(ctx.world).channels.map(publicChannel) };
}

function createChannel(ctx: Ctx): Reply<ManageChannel> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const name = text(body, 'name', 1, 80);
  const kind = typeof body.kind === 'string' ? body.kind : '';
  const config = channelConfig(kind, body.config);
  if (s.channels.length >= MAX_CHANNELS)
    throw conflict('The platform has the maximum number of notification channels.');
  const enabled = body.enabled === undefined || body.enabled === null || body.enabled === true;
  const now = iso(ctx.now);
  const channel: StoredChannel = {
    id: nextRng(ctx, s, 'channel').uuid(),
    name,
    kind,
    config,
    config_summary: summary(kind, config),
    config_readable: true,
    enabled,
    verified_at: null,
    last_success_at: null,
    last_error: '',
    created_at: now,
    updated_at: now,
    refuses: '',
  };
  s.channels.push(channel);
  sortChannels(s);
  audit(ctx, s, 'notification_channel.create', 'notification_channel', channel.id, {
    name,
    kind,
    enabled,
  });
  return { data: publicChannel(channel) };
}

function patchChannel(ctx: Ctx): Reply<ManageChannel> {
  const s = stateOf(ctx.world);
  const channel = findChannel(s, param(ctx, 'id'));
  const body = bodyObject(ctx);
  if (!has(body, 'name') && !has(body, 'config') && !has(body, 'enabled'))
    throw validation([], 'Nothing to change.');
  const details: Record<string, unknown> = {};
  const name = has(body, 'name') ? text(body, 'name', 1, 80) : channel.name;
  const config = has(body, 'config')
    ? channelConfig(channel.kind, body.config, channel.config)
    : null;
  if (has(body, 'enabled') && typeof body.enabled !== 'boolean') {
    throw validation([{ field: 'enabled', message: 'must be true or false' }]);
  }
  if (name !== channel.name) details.name = { before: channel.name, after: name };
  channel.name = name;
  if (config) {
    channel.config = config;
    channel.config_summary = summary(channel.kind, config);
    channel.verified_at = null;
    channel.refuses = '';
    details.config = 'replaced';
  }
  if (typeof body.enabled === 'boolean' && body.enabled !== channel.enabled) {
    details.enabled = { before: channel.enabled, after: body.enabled };
    channel.enabled = body.enabled;
  }
  channel.updated_at = iso(ctx.now);
  sortChannels(s);
  audit(ctx, s, 'notification_channel.update', 'notification_channel', channel.id, details);
  return { data: publicChannel(channel) };
}

function deleteChannel(ctx: Ctx): Reply<undefined> {
  const s = stateOf(ctx.world);
  const channel = findChannel(s, param(ctx, 'id'));
  s.channels = s.channels.filter((entry) => entry.id !== channel.id);
  const rules = s.rules.filter((rule) => rule.channel_id === channel.id).length;
  s.rules = s.rules.filter((rule) => rule.channel_id !== channel.id);
  audit(ctx, s, 'notification_channel.delete', 'notification_channel', channel.id, {
    name: channel.name,
    rules,
  });
  return { data: undefined };
}

function testChannel(ctx: Ctx): Reply<ChannelTestResult> {
  const s = stateOf(ctx.world);
  const channel = findChannel(s, param(ctx, 'id'));
  const sent = channel.refuses === '';
  const now = iso(ctx.now);
  if (sent) {
    channel.verified_at = channel.verified_at ?? now;
    channel.last_success_at = now;
    channel.last_error = '';
  } else {
    channel.last_error = channel.refuses.replace(/^notify: test message: /, '');
  }
  s.deliveries.unshift({
    id: nextRng(ctx, s, 'delivery').uuid(),
    rule_id: null,
    channel_id: channel.id,
    event_type: 'channel.test',
    subject: 'Test message from NetPulse',
    status: sent ? 'sent' : 'failed',
    attempts: 1,
    next_attempt_at: null,
    error: sent ? '' : channel.last_error,
    created_at: now,
    sent_at: sent ? now : null,
  });
  audit(ctx, s, 'notification_channel.test', 'notification_channel', channel.id, { sent });
  return { data: { sent, error: sent ? '' : channel.refuses, channel: publicChannel(channel) } };
}

/** parseFilter of notifications.go. */
function ruleFilter(value: unknown): ManageRuleFilter {
  if (value === undefined || value === null) return { ...EMPTY_FILTER };
  const known = ['events', 'min_severity', 'categories', 'countries', 'asns', 'providers'];
  if (
    typeof value !== 'object' ||
    Array.isArray(value) ||
    Object.keys(value).some((key) => !known.includes(key))
  ) {
    throw validation(
      [
        {
          field: 'filter',
          message:
            'must be an object with the keys events, min_severity, categories, countries, asns, providers',
        },
      ],
      'The filter is not valid.',
    );
  }
  const raw = value as Record<string, unknown>;
  const strings = (key: string): string[] =>
    Array.isArray(raw[key])
      ? (raw[key] as unknown[]).filter((entry): entry is string => typeof entry === 'string')
      : [];
  const filter: ManageRuleFilter = {
    events: strings('events'),
    categories: strings('categories'),
    countries: strings('countries').map((country) => country.toUpperCase()),
    asns: Array.isArray(raw.asns)
      ? (raw.asns as unknown[]).filter((entry): entry is number => typeof entry === 'number')
      : [],
    providers: strings('providers'),
  };
  if (typeof raw.min_severity === 'string' && raw.min_severity !== '')
    filter.min_severity = raw.min_severity;
  const fields: { field: string; message: string }[] = [];
  const bad = (field: string, message: string) =>
    fields.push({ field: `filter.${field}`, message });
  if (filter.events.length > 20) bad('events', 'accepts at most 20 values');
  if (filter.events.some((event) => !EVENT.test(event)))
    bad('events', 'each value must look like incident.created');
  if (filter.min_severity !== undefined && !SEVERITIES.includes(filter.min_severity)) {
    bad('min_severity', `must be one of: ${SEVERITIES.join(', ')}`);
  }
  if (filter.categories.some((category) => !CATEGORIES.includes(category))) {
    bad('categories', 'contains an unknown incident category');
  }
  if (filter.countries.length > 250) bad('countries', 'accepts at most 250 values');
  if (filter.countries.some((country) => !/^[A-Z]{2}$/.test(country)))
    bad('countries', 'each value must be a two-letter country code');
  if (filter.asns.length > 200) bad('asns', 'accepts at most 200 values');
  if (filter.asns.some((asn) => !Number.isInteger(asn) || asn < 1 || asn > 4294967295))
    bad('asns', 'each value must be an AS number');
  if (filter.providers.length > 100) bad('providers', 'accepts at most 100 values');
  if (filter.providers.some((provider) => provider === '' || provider.length > 100)) {
    bad('providers', 'each value must have 1 to 100 characters');
  }
  if (fields.length > 0) throw validation(fields, 'The filter is not valid.');
  return filter;
}

function cooldown(value: unknown): number {
  if (typeof value !== 'number' || !Number.isInteger(value) || value < 60 || value > 86400) {
    throw validation(
      [{ field: 'cooldown_sec', message: 'must be between 60 and 86400' }],
      'The cooldown is out of range.',
    );
  }
  return value;
}

function digest(value: unknown): string {
  if (typeof value !== 'string' || !DIGESTS.includes(value)) {
    throw validation(
      [{ field: 'digest', message: `must be one of: ${DIGESTS.join(', ')}` }],
      'The digest mode is not valid.',
    );
  }
  return value;
}

function platformChannel(s: AccountState, value: unknown): string {
  const id = typeof value === 'string' ? value : '';
  if (!s.channels.some((channel) => channel.id === id)) {
    throw validation(
      [{ field: 'channel_id', message: 'must be the ID of a platform channel' }],
      'The channel does not exist.',
    );
  }
  return id;
}

function sortRules(s: AccountState): void {
  s.rules.sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

function listRules(ctx: Ctx): Reply<ManageRule[]> {
  const s = stateOf(ctx.world);
  const channel = ctx.query.text('channel');
  if (channel !== null && !UUID.test(channel))
    throw validation([{ field: 'channel', message: 'must be a UUID' }]);
  return {
    data: channel === null ? s.rules : s.rules.filter((rule) => rule.channel_id === channel),
  };
}

function createRule(ctx: Ctx): Reply<ManageRule> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const name = text(body, 'name', 1, 80);
  const filter = ruleFilter(body.filter);
  const cool = has(body, 'cooldown_sec') ? cooldown(body.cooldown_sec) : 900;
  const mode = has(body, 'digest') && body.digest !== '' ? digest(body.digest) : 'immediate';
  const channelId = platformChannel(s, body.channel_id);
  if (s.rules.length >= MAX_RULES)
    throw conflict('The platform has the maximum number of notification rules.');
  const now = iso(ctx.now);
  const rule: ManageRule = {
    id: nextRng(ctx, s, 'rule').uuid(),
    channel_id: channelId,
    name,
    enabled: body.enabled === undefined || body.enabled === null || body.enabled === true,
    filter,
    cooldown_sec: cool,
    digest: mode,
    created_at: now,
    updated_at: now,
  };
  s.rules.push(rule);
  sortRules(s);
  audit(ctx, s, 'notification_rule.create', 'notification_rule', rule.id, {
    name,
    channel_id: channelId,
  });
  return { data: rule };
}

function findRule(s: AccountState, id: string): ManageRule {
  const rule = UUID.test(id) ? s.rules.find((entry) => entry.id === id) : undefined;
  if (!rule) throw notFound('Rule not found.');
  return rule;
}

function patchRule(ctx: Ctx): Reply<ManageRule> {
  const s = stateOf(ctx.world);
  const rule = findRule(s, param(ctx, 'id'));
  const body = bodyObject(ctx);
  const fields = ['channel_id', 'name', 'enabled', 'filter', 'cooldown_sec', 'digest'].filter(
    (field) => has(body, field),
  );
  if (fields.length === 0) throw validation([], 'Nothing to change.');
  const next: ManageRule = { ...rule };
  if (has(body, 'name')) next.name = text(body, 'name', 1, 80);
  if (has(body, 'filter')) next.filter = ruleFilter(body.filter);
  if (has(body, 'cooldown_sec')) next.cooldown_sec = cooldown(body.cooldown_sec);
  if (has(body, 'digest')) next.digest = digest(body.digest);
  if (has(body, 'channel_id')) next.channel_id = platformChannel(s, body.channel_id);
  if (has(body, 'enabled')) {
    if (typeof body.enabled !== 'boolean')
      throw validation([{ field: 'enabled', message: 'must be true or false' }]);
    next.enabled = body.enabled;
  }
  next.updated_at = iso(ctx.now);
  Object.assign(rule, next);
  sortRules(s);
  audit(ctx, s, 'notification_rule.update', 'notification_rule', rule.id, { fields });
  return { data: rule };
}

function deleteRule(ctx: Ctx): Reply<undefined> {
  const s = stateOf(ctx.world);
  const rule = findRule(s, param(ctx, 'id'));
  s.rules = s.rules.filter((entry) => entry.id !== rule.id);
  audit(ctx, s, 'notification_rule.delete', 'notification_rule', rule.id, { name: rule.name });
  return { data: undefined };
}

function listDeliveries(ctx: Ctx): Reply<Delivery[]> {
  const s = stateOf(ctx.world);
  const channel = ctx.query.text('channel');
  if (channel !== null && !UUID.test(channel))
    throw validation([{ field: 'channel', message: 'must be a UUID' }]);
  const statuses = ctx.query.list('status');
  if (statuses?.some((status) => !DELIVERY_STATUSES.includes(status))) {
    throw validation([
      { field: 'status', message: `must be one of: ${DELIVERY_STATUSES.join(', ')}` },
    ]);
  }
  const rows = s.deliveries.filter(
    (row) =>
      (channel === null || row.channel_id === channel) &&
      (!statuses || statuses.includes(row.status)),
  );
  const page = paginate(filterAndSort(rows, ctx.query, DELIVERY_LIST), ctx.query);
  return { data: page.data, page: { ...page.page, total: null } };
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

function stored(ctx: Ctx, s: AccountState, key: string): StoredSetting | null {
  if (key === 'scheduler.enabled' || key === 'scheduler.emergency_stop') {
    const own = s.settings.get(key);
    const value =
      key === 'scheduler.enabled'
        ? ctx.world.scheduler.enabled
        : ctx.world.scheduler.emergency_stop;
    if (key === 'scheduler.emergency_stop' && ctx.world.scheduler.stopped_at !== null) {
      return { value, at: iso(ctx.world.scheduler.stopped_at), by: s.actorId };
    }
    return own ? { ...own, value } : null;
  }
  if (key.startsWith('retention.')) {
    const entry = storedRetention(ctx.world).find((row) => row.key === key);
    if (!entry || entry.days === null) return null;
    return {
      value: entry.days,
      at: entry.at ?? iso(ctx.now),
      by: UUID.test(entry.by ?? '') ? (entry.by ?? s.actorId) : s.actorId,
    };
  }
  return s.settings.get(key) ?? null;
}

function loadSettings(ctx: Ctx, s: AccountState): Setting[] {
  return SETTING_DEFS.map((def) => {
    const row = stored(ctx, s, def.key);
    return {
      key: def.key,
      value: row ? row.value : null,
      default: def.def,
      type: def.type,
      description: def.description,
      editable: def.readOnly === '',
      read_only_reason: def.readOnly,
      affects_plans: def.affectsPlans,
      updated_at: row ? row.at : null,
      updated_by: row ? row.by : null,
    };
  });
}

function getSettings(ctx: Ctx): Reply<Setting[]> {
  return { data: loadSettings(ctx, stateOf(ctx.world)) };
}

function patchSettings(ctx: Ctx): Reply<Setting[]> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const keys = Object.keys(body).sort();
  if (keys.length === 0) throw validation([], 'Nothing to change.');
  const fields: { field: string; message: string }[] = [];
  for (const key of keys) {
    const def = SETTING_DEFS.find((entry) => entry.key === key);
    if (!def) fields.push({ field: key, message: 'is not a known setting' });
    else if (def.readOnly !== '')
      fields.push({ field: key, message: `cannot be changed here. ${def.readOnly}` });
    else {
      const message = def.check?.(body[key]) ?? '';
      if (message !== '') fields.push({ field: key, message });
    }
  }
  if (fields.length > 0) throw validation(fields, 'The settings were not changed.');
  const diff: Record<string, unknown> = {};
  const at = iso(ctx.now);
  for (const key of keys) {
    const before = stored(ctx, s, key)?.value ?? null;
    const value = body[key];
    if (JSON.stringify(before) !== JSON.stringify(value)) diff[key] = { before, after: value };
    s.settings.set(key, { value, at, by: s.actorId });
    if (key === 'scheduler.enabled') ctx.world.scheduler.enabled = value as boolean;
  }
  audit(ctx, s, 'settings.update', 'system_settings', '', diff);
  return { data: loadSettings(ctx, s) };
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

export const ACCOUNT_ROUTES: DemoRoute[] = [
  ['GET', `${ADMIN}/users`, listUsers],
  ['POST', `${ADMIN}/users`, inviteUser],
  ['GET', `${ADMIN}/users/:id`, getUser],
  ['PATCH', `${ADMIN}/users/:id`, patchUser],
  ['DELETE', `${ADMIN}/users/:id`, deleteUser],
  ['POST', `${ADMIN}/users/:id/reset-mfa`, resetMfa],
  ['POST', `${ADMIN}/users/:id/revoke-sessions`, revokeSessions],
  ['POST', `${ADMIN}/users/:id/send-password-reset`, sendReset],
  ['GET', `${ADMIN}/roles`, listRoles],
  ['GET', `${ADMIN}/account-deletions`, listDeletions],
  ['POST', `${ADMIN}/account-deletions/:id/cancel`, cancelDeletion],
  ['POST', `${ADMIN}/account-deletions/:id/execute`, executeDeletion],
  ['GET', `${ADMIN}/api-keys`, listKeys],
  ['POST', `${ADMIN}/api-keys`, createKey],
  ['POST', `${ADMIN}/api-keys/:id/rotate`, rotateKey],
  ['DELETE', `${ADMIN}/api-keys/:id`, revokeKey],
  ['GET', `${ADMIN}/audit-logs`, listAudit],
  ['GET', `${ADMIN}/notifications/channels`, listChannels],
  ['POST', `${ADMIN}/notifications/channels`, createChannel],
  ['PATCH', `${ADMIN}/notifications/channels/:id`, patchChannel],
  ['DELETE', `${ADMIN}/notifications/channels/:id`, deleteChannel],
  ['POST', `${ADMIN}/notifications/channels/:id/test`, testChannel],
  ['GET', `${ADMIN}/notifications/rules`, listRules],
  ['POST', `${ADMIN}/notifications/rules`, createRule],
  ['PATCH', `${ADMIN}/notifications/rules/:id`, patchRule],
  ['DELETE', `${ADMIN}/notifications/rules/:id`, deleteRule],
  ['GET', `${ADMIN}/notifications/deliveries`, listDeliveries],
  ['GET', `${ADMIN}/settings`, getSettings],
  ['PATCH', `${ADMIN}/settings`, patchSettings],
];

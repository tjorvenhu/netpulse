/**
 * The route table of the operations center. One entry per page: where it lives, in which
 * sidebar group, which permission it needs and what its page shows.
 *
 * Adding a page:
 *  1. Add an entry here. Its id is the key of title and description in messages/<locale>/routes.ts.
 *  2. Create src/app/(console)/<path>/page.tsx. For a list or a document it is four lines:
 *
 *       import { routePage } from '@/components/records/RoutePage';
 *       const page = routePage('anchors');
 *       export const generateMetadata = page.generateMetadata;
 *       export default page.Page;
 *
 *  3. A list names a source of src/components/records/sources.ts and, for typed rows, its
 *     columns. Replace the generic view with a page of its own (view kind "custom") once the
 *     page needs more. A custom page checks its permission with routeAllowed() and Forbidden
 *     from src/components/records/guard.tsx.
 */

export type RouteGroupId =
  | 'overview'
  | 'infrastructure'
  | 'measurements'
  | 'targets'
  | 'intelligence'
  | 'operations'
  | 'community'
  | 'administration';

export type RouteView =
  /** The page file brings its own implementation. */
  | { kind: 'custom' }
  /**
   * A cursor-paged list in a DataTable. `source` is a key of LIST_SOURCES. `columns` are field
   * paths ("name", "live.nodes_assigned"); without them the columns follow the fields of the rows.
   */
  | { kind: 'list'; source: string; columns?: readonly string[]; search?: boolean; live?: boolean }
  /** One object rendered as definition lists and tables. `source` is a key of DOCUMENT_SOURCES. */
  | { kind: 'document'; source: string };

export interface AdminRoute {
  id: RouteId;
  href: string;
  group: RouteGroupId;
  /** Name of the lucide icon, resolved in the shell. */
  icon: string;
  /** Permission from SessionInfo.permissions. Without it every signed-in operator sees the page. */
  permission?: string;
  view: RouteView;
}

export type RouteId =
  | 'overview'
  | 'nodes'
  | 'anchors'
  | 'groups'
  | 'regions'
  | 'networks'
  | 'coverage'
  | 'measurements'
  | 'plans'
  | 'scheduler'
  | 'jobs'
  | 'campaigns'
  | 'results'
  | 'targets'
  | 'discovery'
  | 'pending'
  | 'providers'
  | 'categories'
  | 'incidents'
  | 'correlation'
  | 'routing'
  | 'anomalies'
  | 'sources'
  | 'releases'
  | 'rollouts'
  | 'pipeline'
  | 'queues'
  | 'health'
  | 'logs'
  | 'contributors'
  | 'registrations'
  | 'trust'
  | 'reports'
  | 'achievements'
  | 'needs'
  | 'communitySettings'
  | 'users'
  | 'roles'
  | 'apiKeys'
  | 'audit'
  | 'notifications'
  | 'settings';

export const ROUTE_GROUPS: readonly RouteGroupId[] = [
  'overview',
  'infrastructure',
  'measurements',
  'targets',
  'intelligence',
  'operations',
  'community',
  'administration',
];

const MEASUREMENT_COLUMNS = [
  'started_at',
  'node.name',
  'target.name',
  'type',
  'ip_version',
  'success',
  'error_class',
  'latency_ms',
  'loss_pct',
] as const;

export const ROUTES: readonly AdminRoute[] = [
  { id: 'overview', href: '/', group: 'overview', icon: 'LayoutDashboard', view: { kind: 'custom' } },

  // Infrastructure
  { id: 'nodes', href: '/nodes', group: 'infrastructure', icon: 'Server', permission: 'nodes.read', view: { kind: 'custom' } },
  {
    id: 'anchors',
    href: '/anchors',
    group: 'infrastructure',
    icon: 'Anchor',
    permission: 'nodes.read',
    view: {
      kind: 'list',
      source: 'anchors',
      search: true,
      columns: ['name', 'status', 'health', 'country', 'city', 'asn', 'agent_version', 'last_heartbeat_at', 'live.measurements_per_min'],
    },
  },
  { id: 'groups', href: '/groups', group: 'infrastructure', icon: 'Boxes', permission: 'nodes.read', view: { kind: 'list', source: 'node-groups' } },
  { id: 'regions', href: '/regions', group: 'infrastructure', icon: 'Map', permission: 'nodes.read', view: { kind: 'list', source: 'regions' } },
  { id: 'networks', href: '/networks', group: 'infrastructure', icon: 'Network', permission: 'nodes.read', view: { kind: 'list', source: 'networks', search: true } },
  { id: 'coverage', href: '/coverage', group: 'infrastructure', icon: 'Globe', permission: 'nodes.read', view: { kind: 'document', source: 'coverage' } },

  // Measurements
  {
    id: 'measurements',
    href: '/measurements',
    group: 'measurements',
    icon: 'Activity',
    permission: 'plans.read',
    view: { kind: 'list', source: 'measurements', columns: MEASUREMENT_COLUMNS, live: true },
  },
  {
    id: 'plans',
    href: '/plans',
    group: 'measurements',
    icon: 'ClipboardList',
    permission: 'plans.read',
    view: {
      kind: 'list',
      source: 'plans',
      columns: ['name', 'status', 'measurement_type', 'bucket', 'interval_sec', 'priority', 'live.targets', 'live.nodes', 'live.requests_per_min', 'updated_at'],
    },
  },
  { id: 'scheduler', href: '/scheduler', group: 'measurements', icon: 'CalendarClock', permission: 'plans.read', view: { kind: 'document', source: 'scheduler' } },
  { id: 'jobs', href: '/jobs', group: 'measurements', icon: 'ListChecks', permission: 'plans.read', view: { kind: 'list', source: 'jobs' } },
  { id: 'campaigns', href: '/campaigns', group: 'measurements', icon: 'Flag', permission: 'plans.read', view: { kind: 'list', source: 'campaigns' } },
  {
    id: 'results',
    href: '/results',
    group: 'measurements',
    icon: 'Database',
    permission: 'plans.read',
    view: { kind: 'list', source: 'measurements', columns: MEASUREMENT_COLUMNS },
  },

  // Targets
  {
    id: 'targets',
    href: '/targets',
    group: 'targets',
    icon: 'Crosshair',
    permission: 'targets.read',
    view: {
      kind: 'list',
      source: 'targets',
      search: true,
      columns: ['name', 'category', 'host', 'status', 'country', 'scope', 'enabled', 'validation_status', 'live.nodes_assigned', 'live.success_rate_1h', 'live.median_latency_ms'],
    },
  },
  { id: 'discovery', href: '/discovery', group: 'targets', icon: 'Radar', permission: 'targets.read', view: { kind: 'list', source: 'discovery/runs' } },
  {
    id: 'pending',
    href: '/targets/pending',
    group: 'targets',
    icon: 'Inbox',
    permission: 'targets.review',
    view: { kind: 'list', source: 'targets-pending', columns: ['name', 'category', 'host', 'source.name', 'approval_basis', 'created_at'] },
  },
  { id: 'providers', href: '/providers', group: 'targets', icon: 'Building2', permission: 'targets.read', view: { kind: 'list', source: 'providers', search: true } },
  { id: 'categories', href: '/categories', group: 'targets', icon: 'Tags', permission: 'targets.read', view: { kind: 'custom' } },

  // Intelligence
  {
    id: 'incidents',
    href: '/incidents',
    group: 'intelligence',
    icon: 'TriangleAlert',
    permission: 'incidents.read',
    view: {
      kind: 'list',
      source: 'incidents',
      columns: ['public_id', 'title', 'severity', 'status', 'category', 'started_at', 'nodes_affected', 'asns_affected'],
    },
  },
  { id: 'correlation', href: '/correlation', group: 'intelligence', icon: 'GitMerge', permission: 'incidents.read', view: { kind: 'document', source: 'correlation' } },
  {
    id: 'routing',
    href: '/routing',
    group: 'intelligence',
    icon: 'Route',
    permission: 'incidents.read',
    view: {
      kind: 'list',
      source: 'routing',
      columns: ['at', 'kind', 'prefix', 'origin_asn', 'severity', 'suspected', 'rpki', 'peers_seen', 'summary'],
    },
  },
  { id: 'anomalies', href: '/anomalies', group: 'intelligence', icon: 'ScanSearch', permission: 'incidents.read', view: { kind: 'list', source: 'anomalies' } },
  { id: 'sources', href: '/sources', group: 'intelligence', icon: 'Rss', permission: 'incidents.read', view: { kind: 'list', source: 'external-status' } },

  // Operations
  { id: 'releases', href: '/releases', group: 'operations', icon: 'Package', permission: 'releases.read', view: { kind: 'list', source: 'releases' } },
  { id: 'rollouts', href: '/rollouts', group: 'operations', icon: 'Rocket', permission: 'releases.read', view: { kind: 'list', source: 'rollouts' } },
  { id: 'pipeline', href: '/pipeline', group: 'operations', icon: 'Workflow', permission: 'system.read', view: { kind: 'document', source: 'pipeline' } },
  { id: 'queues', href: '/queues', group: 'operations', icon: 'Layers', permission: 'system.read', view: { kind: 'list', source: 'queues' } },
  { id: 'health', href: '/health', group: 'operations', icon: 'HeartPulse', permission: 'system.read', view: { kind: 'custom' } },
  { id: 'logs', href: '/logs', group: 'operations', icon: 'ScrollText', permission: 'system.read', view: { kind: 'list', source: 'logs', search: true } },

  // Community
  {
    id: 'contributors',
    href: '/contributors',
    group: 'community',
    icon: 'Users',
    permission: 'community.read',
    view: {
      kind: 'list',
      source: 'contributors',
      search: true,
      columns: ['display_name', 'handle', 'email', 'nodes_online', 'nodes_total', 'countries', 'asns', 'score', 'rank_overall', 'is_public', 'joined_at', 'flags'],
    },
  },
  { id: 'registrations', href: '/registrations', group: 'community', icon: 'UserPlus', permission: 'community.read', view: { kind: 'list', source: 'registrations' } },
  { id: 'trust', href: '/trust', group: 'community', icon: 'ShieldCheck', permission: 'community.read', view: { kind: 'document', source: 'trust' } },
  { id: 'reports', href: '/reports', group: 'community', icon: 'MessageSquareWarning', permission: 'community.read', view: { kind: 'list', source: 'reports' } },
  {
    id: 'achievements',
    href: '/community/achievements',
    group: 'community',
    icon: 'Award',
    permission: 'community.read',
    view: { kind: 'list', source: 'achievements', columns: ['name', 'key', 'category', 'grades', 'limited', 'holders', 'held_by_share', 'criteria'] },
  },
  {
    id: 'needs',
    href: '/community/needs',
    group: 'community',
    icon: 'MapPinned',
    permission: 'community.read',
    view: {
      kind: 'list',
      source: 'needs',
      columns: ['level', 'scope_type', 'country', 'region_name', 'asn', 'network_type', 'reason_code', 'nodes_current', 'nodes_wanted', 'pledges', 'priority'],
    },
  },
  { id: 'communitySettings', href: '/community/settings', group: 'community', icon: 'SlidersHorizontal', permission: 'settings.read', view: { kind: 'document', source: 'community-settings' } },

  // Administration
  { id: 'users', href: '/users', group: 'administration', icon: 'UserCog', permission: 'users.read', view: { kind: 'list', source: 'users', search: true } },
  { id: 'roles', href: '/roles', group: 'administration', icon: 'KeyRound', permission: 'users.read', view: { kind: 'list', source: 'roles' } },
  { id: 'apiKeys', href: '/api-keys', group: 'administration', icon: 'KeySquare', permission: 'users.read', view: { kind: 'list', source: 'api-keys' } },
  { id: 'audit', href: '/audit', group: 'administration', icon: 'History', permission: 'audit.read', view: { kind: 'list', source: 'audit-logs', search: true } },
  { id: 'notifications', href: '/notifications', group: 'administration', icon: 'Bell', permission: 'settings.read', view: { kind: 'list', source: 'notifications/channels' } },
  { id: 'settings', href: '/settings', group: 'administration', icon: 'Settings', permission: 'settings.read', view: { kind: 'document', source: 'settings' } },
];

export function findRoute(id: RouteId): AdminRoute {
  const route = ROUTES.find((entry) => entry.id === id);
  if (!route) throw new Error(`Unknown route "${id}"`);
  return route;
}

/** True when the permissions of a session allow the route. */
export function canSee(route: AdminRoute, permissions: readonly string[]): boolean {
  return route.permission === undefined || permissions.includes(route.permission);
}

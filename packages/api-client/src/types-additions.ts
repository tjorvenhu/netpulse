/**
 * Shapes the frontends need for endpoints that docs/api/contract.md lists without naming a type.
 * They are additive proposals to the contract. Same rules as types.ts: snake_case keys, RFC 3339
 * timestamps, null means "not known".
 *
 * Kept in a separate file so that types.ts can be extended by the backend without conflicts.
 */

import type { NodeAction, Overview, TargetStats } from './types';

/** GET /api/v1/status */
export type PlatformStatus = Pick<Overview, 'platform' | 'observed'>;

/** One element of GET /api/v1/cloud */
export interface CloudProviderStats {
  provider: string;
  regions: TargetStats[];
}

/**
 * Shapes the server sends for routes that types.ts does not describe. They come from the Go
 * handlers (types-public.ts, generated) and are re-exported here so the apps import them from
 * the package root.
 *
 * GET /api/v1/latency-matrix: LatencyMatrix (cells only for pairs with measurements).
 * GET /api/v1/ixps, /ixps/{slug}: RegistryEntity.
 * GET /api/v1/measurements: ExploreResult.
 * GET /api/v1/replay: Replay.
 */
export type {
  ExploreResult,
  ExploreRow,
  LatencyMatrix,
  MatrixCell,
  MatrixRegion,
  RegistryEntity,
  Replay,
} from './types-public';

/** POST /api/v1/auth/login and /api/admin/v1/auth/login */
export interface LoginRequest {
  email: string;
  password: string;
}

/** POST /api/v1/auth/mfa/verify and /api/admin/v1/auth/mfa/verify */
export interface MfaVerifyRequest {
  code: string;
}

/** POST /api/admin/v1/nodes/bulk */
export interface BulkNodeRequest {
  ids: string[];
  action: NodeAction;
}

/**
 * The action applied to all nodes or to none: the server runs it in one transaction and answers
 * with a problem when one node cannot take it.
 */
export interface BulkNodeResult {
  action: NodeAction['action'];
  applied: number;
  node_ids: string[];
}

/**
 * GET /api/admin/v1/search?q= (2 to 100 characters) and CRUD /api/admin/v1/saved-views. These
 * are the server's shapes, generated from its Go types.
 *
 * Search kinds the server sends today: node, target, incident, asn, user. `kind` stays a string,
 * so a newer server can add kinds without breaking a client.
 */
export type {
  SavedView,
  SavedViewCreate,
  SavedViewPatch,
  SearchResponse,
  SearchResult,
} from './types-admin';

/** Tables and tools a saved view can belong to (`scope`). The server rejects other values. */
export type SavedViewScope =
  | 'admin.nodes'
  | 'admin.targets'
  | 'admin.incidents'
  | 'admin.measurements'
  | 'admin.anomalies'
  | 'admin.audit'
  | 'admin.users'
  | 'explore';

/**
 * What the tables of the operations center store in `SavedView.query`. The server keeps any JSON
 * object of at most 16 KiB, so a reader checks every field before it uses it.
 */
export interface SavedViewState {
  q?: string;
  /** Filter id to selected values. */
  filters?: Record<string, string[]>;
  /** "field" or "-field". */
  sort?: string;
  /** Visible column ids in display order. */
  columns?: string[];
  dense?: boolean;
}

/**
 * A row of an admin list whose shape the contract does not define yet. The operations center
 * renders such rows with columns derived from the keys, until the page gets a typed table.
 */
export type AdminRecord = { id: string } & Record<string, unknown>;

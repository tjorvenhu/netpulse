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

export interface BulkNodeResult {
  succeeded: string[];
  failed: { id: string; code: string; detail: string }[];
}

/** GET /api/admin/v1/search?q= */
export interface SearchResult {
  kind: 'node' | 'target' | 'incident' | 'network' | 'country' | 'contributor' | 'page';
  id: string;
  label: string;
  /** Second line: a technical value such as an ASN, a host or a public id. */
  detail: string;
  /** Path inside the operations center. */
  href: string;
}

/** CRUD /api/admin/v1/saved-views */
export interface SavedView {
  id: string;
  /** Which table the view belongs to, e.g. "nodes". */
  resource: string;
  name: string;
  shared: boolean;
  owner: { id: string; label: string } | null;
  state: SavedViewState;
  created_at: string;
  updated_at: string;
}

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

export type SavedViewInput = Pick<SavedView, 'resource' | 'name' | 'shared' | 'state'>;

/**
 * A row of an admin list whose shape the contract does not define yet. The operations center
 * renders such rows with columns derived from the keys, until the page gets a typed table.
 */
export type AdminRecord = { id: string } & Record<string, unknown>;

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

/** GET /api/v1/latency-matrix */
export interface LatencyMatrix {
  regions: { code: string; name: string }[];
  /** cells[from][to] is the median latency in ms, null without data. */
  cells: (number | null)[][];
  resolution: string;
}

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

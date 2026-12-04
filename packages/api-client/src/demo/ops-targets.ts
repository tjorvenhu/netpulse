/**
 * Demo handlers of the target registry beyond routes-admin.ts: editing, merging, history,
 * observers, providers, entities, the blocklist and discovery. Shapes follow types-ops.ts, which
 * is generated from the server.
 */

import type { Handler } from './http';

/** Routes of this file, registered by index.ts before the generic record lists. Paths below /api/admin/v1. */
export const OPS_TARGETS_ROUTES: [method: 'GET' | 'POST' | 'PATCH' | 'DELETE', path: string, handler: Handler][] = [];

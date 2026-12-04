/**
 * Demo handlers of the node area of the operations center: node groups, policies, enrollment
 * tokens, registrations, regions and networks. Shapes follow types-ops.ts, which is generated
 * from the server.
 */

import type { Handler } from './http';

/** Routes of this file, registered by index.ts before the generic record lists. Paths below /api/admin/v1. */
export const OPS_NODES_ROUTES: [method: 'GET' | 'POST' | 'PATCH' | 'DELETE', path: string, handler: Handler][] = [];

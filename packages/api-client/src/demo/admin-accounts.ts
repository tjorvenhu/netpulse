/**
 * Demo handlers of the admin API. Administration: users, roles, API keys, audit log, notifications, settings.
 * Typed after packages/api-client/src/types-admin-ops.ts. Registered in index.ts before the
 * older handlers, so they win where both match.
 */

import type { DemoRoute } from './http';

export const ACCOUNT_ROUTES: DemoRoute[] = [];

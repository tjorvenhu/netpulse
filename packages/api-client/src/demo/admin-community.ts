/**
 * Demo handlers of the admin API. Community administration: reports, trust, stats, reserved handles, and typed overrides of the community admin routes.
 * Typed after packages/api-client/src/types-admin-ops.ts. Registered in index.ts before the
 * older handlers, so they win where both match.
 */

import type { DemoRoute } from './http';

export const COMMUNITY_ADMIN_ROUTES: DemoRoute[] = [];

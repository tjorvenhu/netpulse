/**
 * Demo handlers of the admin API. Intelligence: incidents, anomalies, correlation, routing, external sources, coverage.
 * Typed after packages/api-client/src/types-admin-ops.ts. Registered in index.ts before the
 * older handlers, so they win where both match.
 */

import type { DemoRoute } from './http';

export const INTEL_ROUTES: DemoRoute[] = [];

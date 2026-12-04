/**
 * Demo handlers of the admin API. Operations: releases, rollouts, pipeline, queues, storage, logs.
 * Typed after packages/api-client/src/types-admin-ops.ts. Registered in index.ts before the
 * older handlers, so they win where both match.
 */

import type { DemoRoute } from './http';

export const PLATFORM_ROUTES: DemoRoute[] = [];

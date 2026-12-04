/**
 * Demo handlers of measurement planning beyond routes-admin.ts: plan editing, jobs, campaigns
 * and the assignment list. Shapes follow types-ops.ts, which is generated from the server.
 */

import type { AdminNode, AdminTarget, MeasurementType } from '../types';
import type { Job } from '../types-ops';
import { type Ctx, type Handler, type Reply } from './http';
import { listReply, oneOf, type ListSpec } from './lists';
import type { World } from './model';
import { iso, MINUTE } from './rng';
import { nextId } from './world';

const jobsByWorld = new WeakMap<World, Job[]>();

/** The one-off jobs of the world, newest first. Built once per world, then changed by requests. */
export function demoJobs(world: World): Job[] {
  let jobs = jobsByWorld.get(world);
  if (!jobs) {
    jobs = [];
    jobsByWorld.set(world, jobs);
  }
  return jobs;
}

/** The job behind the node action "diagnostic". */
export function queueDiagnosticJob(world: World, now: number, node: AdminNode, target: AdminTarget, type: MeasurementType): Job {
  const job: Job = {
    id: nextId(world, 'job'),
    campaign: null,
    node: { id: node.id, name: node.name },
    target: { id: target.id, name: target.name },
    measurement_type: type,
    params: {},
    ip_version: 0,
    priority: 80,
    timeout_ms: 10000,
    repeat: 1,
    max_retries: 0,
    status: 'queued',
    not_before: iso(now),
    not_after: iso(now + 10 * MINUTE),
    leased_at: null,
    completed_at: null,
    results_received: 0,
    created_by: null,
    created_at: iso(now),
  };
  demoJobs(world).unshift(job);
  return job;
}

const JOB_LIST: ListSpec<Job> = {
  filters: {
    node: (item, values) => oneOf(item.node.id, values),
    target: (item, values) => oneOf(item.target.id, values),
    campaign: (item, values) => oneOf(item.campaign?.id, values),
    status: (item, values) => oneOf(item.status, values),
    type: (item, values) => oneOf(item.measurement_type, values),
  },
};

export function jobs(ctx: Ctx): Reply<Job[]> {
  return listReply(demoJobs(ctx.world), ctx.query, JOB_LIST);
}

/** Routes of this file, registered by index.ts before the generic record lists. Paths below /api/admin/v1. */
export const OPS_PLANNING_ROUTES: [method: 'GET' | 'POST' | 'PATCH' | 'DELETE', path: string, handler: Handler][] = [
  ['GET', '/jobs', jobs],
];

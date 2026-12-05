import type { ApiError, ServerUpdateJob, ServerUpdateState } from '@netpulse/api-client';

/** The steps of an update in the order the host updater writes them. */
export const UPDATE_STEPS = [
  'requested',
  'queued',
  'verifying',
  'backup',
  'pulling',
  'restarting',
  'health_check',
  'done',
] as const satisfies readonly ServerUpdateState[];

export type UpdateStep = (typeof UPDATE_STEPS)[number];
export type StepState = 'done' | 'current' | 'waiting';

/** Poll interval while an update is requested or running, and while the server does not answer. */
export const ACTIVE_POLL_MS = 3_000;
/** Poll interval otherwise: the host updater checks for releases every 6 hours. */
export const IDLE_POLL_MS = 60_000;

/** True while the update still runs: neither done nor failed. */
export function isRunning(job: ServerUpdateJob | null | undefined): boolean {
  return job != null && job.state !== 'done' && job.state !== 'failed';
}

/** The state of every step for a running or finished job. A failed job has no step list. */
export function stepStates(job: ServerUpdateJob): { step: UpdateStep; state: StepState }[] {
  if (job.state === 'failed') return [];
  const current = UPDATE_STEPS.indexOf(job.state);
  return UPDATE_STEPS.map((step, index) => ({
    step,
    state: job.state === 'done' || index < current ? 'done' : index === current ? 'current' : 'waiting',
  }));
}

/**
 * The job as the page shows it while the server does not answer: an update that had not reached
 * the restart yet is restarting now. Later steps stay as they are.
 */
export function restartingView(job: ServerUpdateJob): ServerUpdateJob {
  if (!isRunning(job)) return job;
  const at = UPDATE_STEPS.indexOf(job.state as UpdateStep);
  return at < UPDATE_STEPS.indexOf('restarting') ? { ...job, state: 'restarting' } : job;
}

/**
 * True for the answers a restarting stack gives: no connection, or the proxy in front reporting
 * that the server or the operations center is not there (502, 503, 504).
 */
export function isRestartError(error: ApiError | undefined): boolean {
  if (!error) return false;
  return error.code === 'network' || error.status === 0 || [502, 503, 504].includes(error.status);
}

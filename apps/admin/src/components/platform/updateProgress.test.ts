import { describe, expect, it } from 'vitest';

import { ApiError, type ServerUpdateJob } from '@netpulse/api-client';

import { isRestartError, isRunning, restartingView, stepStates, UPDATE_STEPS } from './updateProgress';

const job = (state: ServerUpdateJob['state']): ServerUpdateJob => ({
  id: '0190a1b2-0000-7000-8000-000000000001',
  version: '1.4.0',
  from_version: '1.3.0',
  state,
  reason: state === 'failed' ? 'health' : null,
  message: '',
  rolled_back: false,
  backup: null,
  requested_at: null,
  started_at: null,
  updated_at: '2026-12-04T10:00:00Z',
  finished_at: null,
  log_tail: [],
});

const problem = (status: number, code: string) =>
  new ApiError({ type: 'about:blank', title: 't', status, code });

describe('update progress', () => {
  it('marks the steps before the current one done and the ones after it waiting', () => {
    const states = stepStates(job('pulling'));
    expect(states.map((s) => s.step)).toEqual([...UPDATE_STEPS]);
    expect(states.map((s) => s.state)).toEqual(['done', 'done', 'done', 'done', 'current', 'waiting', 'waiting', 'waiting']);
  });

  it('marks every step done for a finished update and lists none for a failed one', () => {
    expect(stepStates(job('done')).every((s) => s.state === 'done')).toBe(true);
    expect(stepStates(job('failed'))).toEqual([]);
  });

  it('shows the restart as the running step while the server is away', () => {
    expect(restartingView(job('pulling')).state).toBe('restarting');
    expect(restartingView(job('health_check')).state).toBe('health_check');
    expect(restartingView(job('done')).state).toBe('done');
    const states = stepStates(restartingView(job('backup')));
    expect(states.filter((s) => s.state === 'current').map((s) => s.step)).toEqual(['restarting']);
  });

  it('runs until done or failed', () => {
    expect(isRunning(job('requested'))).toBe(true);
    expect(isRunning(job('health_check'))).toBe(true);
    expect(isRunning(job('done'))).toBe(false);
    expect(isRunning(job('failed'))).toBe(false);
    expect(isRunning(null)).toBe(false);
  });

  it('takes no connection and 502, 503, 504 for a restart, nothing else', () => {
    expect(isRestartError(problem(0, 'network'))).toBe(true);
    expect(isRestartError(problem(502, 'bad_gateway'))).toBe(true);
    expect(isRestartError(problem(503, 'unavailable'))).toBe(true);
    expect(isRestartError(problem(504, 'timeout'))).toBe(true);
    expect(isRestartError(problem(403, 'forbidden'))).toBe(false);
    expect(isRestartError(problem(500, 'internal'))).toBe(false);
    expect(isRestartError(undefined)).toBe(false);
  });
});

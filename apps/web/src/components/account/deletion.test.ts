import { describe, expect, it } from 'vitest';

import type { MeasurementErasure } from '@netpulse/api-client';

import {
  codeComplete,
  deletionRequest,
  erasureOpen,
  erasureProgress,
  latestErasure,
} from './deletion';

function erasure(id: string, nodeId: string | null, patch: Partial<MeasurementErasure> = {}): MeasurementErasure {
  return {
    id,
    kind: 'node',
    node_id: nodeId,
    blocklist_id: null,
    scope_kind: '',
    scope_value: '',
    targets: 0,
    origin: 'owner',
    status: 'pending',
    tables: ['measurements', 'traceroutes', 'node_metrics'],
    tables_done: [],
    rows_deleted: 0,
    cutoff: '2026-12-01T00:00:00Z',
    attempts: 0,
    last_error: '',
    requested_by: null,
    created_at: '2026-12-01T00:00:00Z',
    started_at: null,
    finished_at: null,
    ...patch,
  };
}

describe('account deletion request', () => {
  it('sends exactly one proof with the choices', () => {
    expect(deletionRequest({ kind: 'password', password: 'secret' }, { immediately: false, erase: true })).toEqual({
      password: 'secret',
      immediately: false,
      erase_measurements: true,
    });
    expect(deletionRequest({ kind: 'code', code: ' abcde-fghij ' }, { immediately: true, erase: false })).toEqual({
      code: 'abcde-fghij',
      immediately: true,
      erase_measurements: false,
    });
    expect(
      deletionRequest({ kind: 'passkey', challenge_id: 'c1', credential: { id: 'k' } }, { immediately: false, erase: false }),
    ).toEqual({ challenge_id: 'c1', credential: { id: 'k' }, immediately: false, erase_measurements: false });
  });

  it.each([
    ['abcde-fghij', true],
    ['ABCDE FGHIJ', true],
    ['abcdefghij', true],
    ['abcde-fghi', false],
    ['', false],
  ])('code %j is complete: %s', (code, want) => {
    expect(codeComplete(code)).toBe(want);
  });
});

describe('measurement erasures', () => {
  it('finds the newest request of a node', () => {
    const list = [erasure('3', 'a'), erasure('2', 'b'), erasure('1', 'a')];
    expect(latestErasure(list, 'a')?.id).toBe('3');
    expect(latestErasure(list, 'c')).toBeUndefined();
    expect(latestErasure(undefined, 'a')).toBeUndefined();
  });

  it('counts cleared tables of the request only', () => {
    const entry = erasure('1', 'a', { tables_done: ['measurements', 'node_metrics', 'old_table'] });
    expect(erasureProgress(entry)).toEqual({ done: 2, total: 3 });
  });

  it.each([
    ['pending', true],
    ['running', true],
    ['done', false],
    ['failed', false],
  ] as const)('%s is open: %s', (status, want) => {
    expect(erasureOpen(status)).toBe(want);
  });
});

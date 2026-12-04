import type {
  MeasurementErasure,
  MeasurementErasureKind,
  MeasurementErasureStatus,
} from '@netpulse/api-client';

export const ERASURE_KINDS: readonly MeasurementErasureKind[] = ['node', 'network'];
export const ERASURE_STATUSES: readonly MeasurementErasureStatus[] = [
  'pending',
  'running',
  'done',
  'failed',
];

/** Mark kinds of parts.tsx per status: each has its own icon, not only its own color. */
export function erasureMark(status: string): 'pending' | 'info' | 'ok' | 'crit' | 'waiting' {
  switch (status) {
    case 'pending':
      return 'pending';
    case 'running':
      return 'info';
    case 'done':
      return 'ok';
    case 'failed':
      return 'crit';
    default:
      return 'waiting';
  }
}

/** Cleared tables of the request. A table counts once even when a retry recorded it twice. */
export function erasureProgress(erasure: Pick<MeasurementErasure, 'tables' | 'tables_done'>): {
  done: number;
  total: number;
} {
  const done = new Set(erasure.tables_done.filter((table) => erasure.tables.includes(table)));
  return { done: done.size, total: erasure.tables.length };
}

/** The `status` query of GET /erasures: the chosen statuses, comma-separated. */
export function statusParam(selected: readonly string[] | undefined): string | undefined {
  const known = (selected ?? []).filter((value) =>
    (ERASURE_STATUSES as readonly string[]).includes(value),
  );
  return known.length > 0 ? known.join(',') : undefined;
}

/** The single kind of the filter, when exactly one known kind is chosen. */
export function kindParam(
  selected: readonly string[] | undefined,
): MeasurementErasureKind | undefined {
  const value = selected?.[0];
  return selected?.length === 1 && (ERASURE_KINDS as readonly string[]).includes(value ?? '')
    ? (value as MeasurementErasureKind)
    : undefined;
}

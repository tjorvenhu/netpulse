import type { ReportKind } from '@netpulse/api-client';

/** abuse_reports.kind, in the order of the form. Plain module: the report page reads it on the server. */
export const REPORT_KINDS: readonly ReportKind[] = ['opt_out', 'abuse', 'data_removal', 'other'];

export function reportKind(value: unknown): ReportKind {
  return REPORT_KINDS.find((kind) => kind === value) ?? 'opt_out';
}

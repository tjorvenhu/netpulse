import type { TagTone } from '@netpulse/ui';

/** Values of the API and the tone of their tag. The words come from the `community` messages. */

export const REPORT_STATUSES = ['open', 'in_progress', 'resolved', 'rejected'] as const;
export const REPORT_KINDS = ['opt_out', 'abuse', 'data_removal', 'other'] as const;
export const FLAG_CODES = ['prefix_cluster', 'enrollment_burst', 'identical_capabilities', 'score_jump'] as const;
export const NEED_STATUSES = ['open', 'closed'] as const;

export function reportTone(status: string): TagTone {
  if (status === 'open') return 'warn';
  if (status === 'in_progress') return 'info';
  return 'neutral';
}

export function trustTone(level: string): TagTone {
  if (level === 'trusted') return 'accent';
  if (level === 'reduced' || level === 'pending') return 'warn';
  if (level === 'quarantined' || level === 'revoked') return 'crit';
  return 'neutral';
}

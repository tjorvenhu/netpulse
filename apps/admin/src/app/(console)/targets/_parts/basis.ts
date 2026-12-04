import type { AdminTarget } from '@netpulse/api-client';

export const APPROVAL_BASES = [
  'public_service',
  'operator_documented',
  'own_infrastructure',
  'explicit_permission',
  'community_submitted',
] as const;

export type ApprovalBasis = (typeof APPROVAL_BASES)[number];

export function isApprovalBasis(value: string): value is ApprovalBasis {
  return (APPROVAL_BASES as readonly string[]).includes(value);
}

/** The basis all given targets share, or '' when they differ or have none. */
export function commonBasis(
  targets: readonly Pick<AdminTarget, 'approval_basis'>[],
): ApprovalBasis | '' {
  const first = targets[0]?.approval_basis ?? '';
  if (!isApprovalBasis(first)) return '';
  return targets.every((target) => target.approval_basis === first) ? first : '';
}

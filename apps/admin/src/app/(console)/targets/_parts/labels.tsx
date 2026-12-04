'use client';

import type {
  AdminTarget,
  MeasurementType,
  TargetCategory,
  TargetStatus,
} from '@netpulse/api-client';
import { Tag, type TagTone } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export const TARGET_STATUSES: readonly TargetStatus[] = [
  'pending_review',
  'approved',
  'rejected',
  'disabled',
  'opted_out',
];

export const TARGET_CATEGORIES: readonly TargetCategory[] = [
  'dns_resolver',
  'dns_root',
  'dns_tld',
  'dns_authoritative',
  'cloud',
  'cdn',
  'ixp',
  'isp',
  'service',
  'anchor',
  'ntp',
  'reference',
  'test',
  'throughput',
];

export const TARGET_SCOPES: readonly AdminTarget['scope'][] = [
  'global',
  'continental',
  'regional',
  'local',
];

export const MEASUREMENT_TYPES: readonly MeasurementType[] = [
  'ping',
  'dns',
  'http',
  'tcp',
  'tls',
  'traceroute',
  'ntp',
  'quic',
  'throughput',
];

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

/** protocol.AllowedPorts: destination ports a measurement may use unless the target is an anchor. */
export const ALLOWED_PORTS: Partial<Record<MeasurementType, number[]>> = {
  dns: [53, 853, 443],
  http: [80, 443, 8080, 8443],
  tcp: [53, 80, 443, 853, 8080, 8443],
  tls: [443, 853, 8443],
  traceroute: [33434, 80, 443, 53],
  ntp: [123],
  quic: [443, 853],
};

/** Review actions of the API and the statuses each may start from. */
export const REVIEW_FROM: Record<ReviewAction, readonly TargetStatus[]> = {
  approve: ['pending_review', 'rejected', 'disabled'],
  reject: ['pending_review'],
  disable: ['pending_review', 'approved'],
  opt_out: ['pending_review', 'approved', 'rejected', 'disabled'],
};

export type ReviewAction = 'approve' | 'reject' | 'disable' | 'opt_out';

export const REVIEW_ACTIONS: readonly ReviewAction[] = ['approve', 'reject', 'disable', 'opt_out'];

const STATUS_TONE: Record<TargetStatus, TagTone> = {
  pending_review: 'info',
  approved: 'accent',
  rejected: 'crit',
  disabled: 'neutral',
  opted_out: 'warn',
};

/** The status of a target as a word in a tag. The word carries the state, the tone only helps. */
export function TargetStatusTag({ status }: { status: TargetStatus }) {
  const t = useT();
  return (
    <Tag tone={STATUS_TONE[status]} size="sm">
      {t(`state.targetStatus.${status}`)}
    </Tag>
  );
}

const VALIDATION_TONE: Record<AdminTarget['validation_status'], TagTone> = {
  ok: 'accent',
  failing: 'crit',
  unknown: 'neutral',
};

export function ValidationTag({ status }: { status: AdminTarget['validation_status'] }) {
  const t = useT();
  return (
    <Tag tone={VALIDATION_TONE[status]} size="sm">
      {t(`opsTargets.validation.${status}`)}
    </Tag>
  );
}

/** The approval basis as text. Values outside the list of the API are shown as they are. */
export function useBasisLabel(): (basis: string) => string {
  const t = useT();
  return (basis) => {
    if (basis === '') return t('opsTargets.basis.none');
    return isApprovalBasis(basis) ? t(`opsTargets.basis.${basis}`) : basis;
  };
}

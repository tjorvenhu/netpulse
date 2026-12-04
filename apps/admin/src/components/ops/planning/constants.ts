import type {
  MeasurementType,
  NetworkType,
  SchedulerBucket,
  TargetCategory,
} from '@netpulse/api-client';

/** Rows per request of the planning lists. */
export const PAGE_SIZE = 50;

export const MEASUREMENT_TYPES = [
  'ping',
  'dns',
  'http',
  'tcp',
  'tls',
  'traceroute',
  'ntp',
  'quic',
  'throughput',
] as const satisfies readonly MeasurementType[];

export const BUCKETS = [
  'regional',
  'global_reference',
  'supra_regional',
  'diagnostic',
  'node_to_node',
] as const satisfies readonly SchedulerBucket[];

export const PLAN_STATUSES = ['draft', 'active', 'paused', 'archived'] as const;
export const JOB_STATUSES = [
  'queued',
  'leased',
  'completed',
  'failed',
  'expired',
  'cancelled',
] as const;
export const CAMPAIGN_STATUSES = [
  'scheduled',
  'running',
  'paused',
  'completed',
  'cancelled',
  'expired',
] as const;
export const CAMPAIGN_KINDS = ['manual', 'diagnostic', 'regional', 'global'] as const;

export const TARGET_CATEGORIES = [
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
] as const satisfies readonly TargetCategory[];

export const NETWORK_TYPES = [
  'DC',
  'RES',
  'MOB',
  'ENT',
  'EDU',
  'UNK',
] as const satisfies readonly NetworkType[];

/** Trust levels a selector may ask for. Quarantined and revoked nodes never measure. */
export const SELECTABLE_TRUST = ['pending', 'reduced', 'trusted'] as const;

/** Server bounds, from backend/internal/adminapi/ops and protocol/params.go. */
export const LIMITS = {
  minIntervalSec: 30,
  minTracerouteIntervalSec: 300,
  maxIntervalSec: 86_400,
  minTimeoutMs: 100,
  maxTimeoutMs: 60_000,
  maxJobNodes: 50,
  maxJobRepeat: 5,
  maxJobRetries: 2,
  maxJobValidityMin: 60,
  maxCampaignTargets: 20,
  maxCampaignJobs: 1000,
  maxCampaignDays: 7,
  maxResultWindowMs: 24 * 3_600_000,
} as const;

export function isMeasurementType(value: string): value is MeasurementType {
  return (MEASUREMENT_TYPES as readonly string[]).includes(value);
}

/** Vocabulary of incidents. A plain module, so server pages can import it too. */

import type { IncidentCategory, IncidentStatus, Severity } from '@netpulse/api-client';

export const INCIDENT_STATUSES: IncidentStatus[] = [
  'suspected',
  'investigating',
  'confirmed',
  'monitoring',
  'resolved',
  'false_positive',
];
export const OPEN_STATUSES: IncidentStatus[] = ['suspected', 'investigating', 'confirmed', 'monitoring'];
export const SEVERITIES: Severity[] = ['informational', 'minor', 'moderate', 'major', 'critical'];
export const IMPACTS = ['degraded', 'outage', 'unknown'] as const;
export const CATEGORIES: IncidentCategory[] = [
  'global_internet_outage',
  'regional_internet_outage',
  'isp_outage',
  'cloud_region_outage',
  'datacenter_connectivity',
  'dns_resolver_outage',
  'authoritative_dns_issue',
  'cdn_degradation',
  'routing_anomaly',
  'ipv6_connectivity',
  'ipv4_connectivity',
  'tls_infrastructure',
  'service_outage',
  'elevated_latency',
  'packet_loss',
  'potential_bgp_hijack',
  'measurement_infrastructure',
];

export function isClosed(status: string): boolean {
  return status === 'resolved' || status === 'false_positive';
}

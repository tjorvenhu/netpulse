import type { DiscoverySource } from '@netpulse/api-client';

/**
 * Sources the switch of PATCH /discovery/sources/{id} governs. Routing reads RIS Live, RPKI
 * and RouteViews by its own settings, and the built-in catalog always loads.
 */
export function switchable(source: DiscoverySource): boolean {
  return !['stream', 'archive', 'dataset', 'builtin'].includes(source.kind);
}

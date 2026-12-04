import type { ObservedState, RegistryEntity, TargetStats } from '@netpulse/api-client';

const STATES: readonly string[] = ['operational', 'degraded', 'outage', 'unknown', 'insufficient_data'];

/** The state as the API sends it. A value outside the vocabulary counts as unknown. */
export function observedState(state: string): ObservedState {
  return (STATES.includes(state) ? state : 'unknown') as ObservedState;
}

/** The observation with the most reporting nodes: the values of the list come from it. */
export function mainObservation(entity: RegistryEntity): TargetStats | null {
  let best: TargetStats | null = null;
  for (const entry of entity.observations) {
    if (best === null || entry.nodes_reporting > best.nodes_reporting) best = entry;
  }
  return best;
}

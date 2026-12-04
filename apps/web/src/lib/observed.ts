import type { ObservedState, Overview, RegistryEntity, TargetStats } from '@netpulse/api-client';
import type { Translator } from '@netpulse/i18n';
import type { Messages } from '@/i18n/dictionaries';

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

/**
 * What the observed state is based on, in the reader's language. A code this
 * build does not know keeps the English sentence of the API.
 */
export function observedBasis(t: Translator<Messages>, observed: Overview['observed']): string {
  const r = observed.reporting;
  const reported = () =>
    t('overview.state.basisText.reported', {
      nodes: r.nodes,
      networks: r.networks,
      countries: r.countries,
      minutes: r.window_min,
    });
  switch (observed.basis_code) {
    case 'platform_not_operational':
      return t('overview.state.basisText.platformNotOperational');
    case 'no_measurements':
      return t('overview.state.basisText.noMeasurements', { minutes: r.window_min });
    case 'insufficient_coverage':
      return `${reported()} ${t('overview.state.basisText.tooLittle')}`;
    case 'no_incidents':
      return `${t('overview.state.basisText.noIncidents')} ${reported()}`;
    case 'open_incidents': {
      const severity = observed.highest_severity;
      if (!severity) return observed.basis;
      const open = t('overview.state.basisText.openIncidents', {
        count: observed.active_incidents,
        severity: t(`state.severity.${severity}`),
      });
      return `${open} ${reported()}`;
    }
    default:
      return observed.basis;
  }
}

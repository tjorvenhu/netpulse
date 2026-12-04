'use client';

import type { PlanSimulation } from '@netpulse/api-client';
import { Banner, DefinitionList, Value } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './planning.module.css';

/** What POST /plans/simulate answered: counts, budgets, warnings. */
export function SimulationResult({ result }: { result: PlanSimulation }) {
  const t = useT();
  return (
    <div className={styles.simulation} aria-live="polite">
      <DefinitionList
        variant="columns"
        dense
        items={[
          {
            id: 'targets',
            term: t('opsPlanning.simulation.targets'),
            value: <Value value={result.targets} unit="integer" />,
          },
          {
            id: 'nodes',
            term: t('opsPlanning.simulation.nodes'),
            value: <Value value={result.nodes} unit="integer" />,
          },
          {
            id: 'assignments',
            term: t('opsPlanning.simulation.assignments'),
            value: <Value value={result.assignments} unit="integer" />,
          },
          {
            id: 'requests',
            term: t('opsPlanning.simulation.requests'),
            value: <Value value={result.requests_per_min} unit="decimal" />,
          },
          {
            id: 'bytes',
            term: t('opsPlanning.simulation.bytes'),
            value: <Value value={result.estimated_bytes_day} unit="bytes" />,
          },
          {
            id: 'per-target',
            term: t('opsPlanning.simulation.perTarget'),
            value: t('opsPlanning.simulation.perTargetValue', {
              value: result.per_target_max_requests_per_min,
            }),
          },
        ]}
      />
      {result.warnings.length > 0 ? (
        <Banner tone="warn" title={t('opsPlanning.simulation.warnings')}>
          <ul className={styles.list}>
            {result.warnings.map((warning) => (
              <li key={warning}>{warning}</li>
            ))}
          </ul>
        </Banner>
      ) : (
        <span className={styles.quiet}>{t('opsPlanning.simulation.noWarnings')}</span>
      )}
      {result.targets_over_budget.length > 0 ? (
        <div>
          <span className={styles.label}>{t('opsPlanning.simulation.targetsOverBudget')}</span>
          <ul className={styles.list}>
            {result.targets_over_budget.map((entry) => (
              <li key={entry.target_id}>
                {entry.name}:{' '}
                {t('opsPlanning.simulation.requested', {
                  requested: entry.requested_per_min,
                  budget: entry.budget_per_min,
                })}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {result.nodes_over_budget.length > 0 ? (
        <div>
          <span className={styles.label}>{t('opsPlanning.simulation.nodesOverBudget')}</span>
          <ul className={styles.list}>
            {result.nodes_over_budget.map((entry) => (
              <li key={entry.node_id}>
                {entry.name}: {entry.reason}
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  );
}

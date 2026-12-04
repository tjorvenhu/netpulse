'use client';

import type { CoverageSummary } from '@netpulse/api-client/types';
import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { NoData } from '../Value/NoData';
import styles from './CoverageLine.module.css';

export interface CoverageLineProps {
  /** `meta.coverage` of the envelope. Without it the line says "no data". */
  coverage: CoverageSummary | null | undefined;
  /** Hide the level word when the coverage is enough. Default true. */
  quietWhenEnough?: boolean;
  className?: string;
}

/**
 * The coverage line that ends every aggregate: "n nodes · n networks · n countries", and the
 * coverage level when it is limited or insufficient. It tells the reader how much of the world
 * a number rests on.
 */
export function CoverageLine({ coverage, quietWhenEnough = true, className }: CoverageLineProps) {
  const t = useSharedT();
  if (!coverage) {
    return (
      <p className={cx(styles.line, className)}>
        <NoData />
      </p>
    );
  }
  const showLevel = !(quietWhenEnough && coverage.level === 'enough');
  return (
    <p className={cx(styles.line, className)} data-level={coverage.level}>
      <span>{t('ui.coverage.nodes', { count: coverage.nodes_reporting })}</span>
      <span className={styles.dot} aria-hidden="true">
        ·
      </span>
      <span>{t('ui.coverage.networks', { count: coverage.asns })}</span>
      <span className={styles.dot} aria-hidden="true">
        ·
      </span>
      <span>{t('ui.coverage.countries', { count: coverage.countries })}</span>
      {showLevel ? (
        <span className={styles.level}>
          <span className={styles.levelMark} data-level={coverage.level} aria-hidden="true" />
          {t.dynamic(`state.coverage.${coverage.level}`, undefined, coverage.level)}
        </span>
      ) : null}
    </p>
  );
}

'use client';

import type { ScoreComponent } from '@netpulse/api-client';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { NoData } from '../Value/NoData';
import styles from './ScoreBreakdown.module.css';

export interface ScoreBreakdownProps {
  /** The components of a ContributionScore. */
  components: ScoreComponent[];
  /** The total score. null shows "no data". */
  score?: number | null;
  /** Upper end of the scale. Default 1000. */
  maxScore?: number;
  /** False while the contributor is not ranked yet. The reason is shown instead of a total. */
  eligible?: boolean;
  notEligibleReason?: string | null;
  /** Only the segmented bar with labels and points, without the explanation sentences. */
  compact?: boolean;
  className?: string;
}

/**
 * How a contribution score comes about: one horizontal bar cut into the components, each
 * segment as wide as its maximum and filled to its points, then every component with its
 * points, its maximum and the sentence that explains the value. A score is only shown with
 * its parts.
 */
export function ScoreBreakdown({
  components,
  score,
  maxScore = 1000,
  eligible = true,
  notEligibleReason,
  compact,
  className,
}: ScoreBreakdownProps) {
  const t = useSharedT();
  const fmt = useFormatters();
  const totalMax = components.reduce((sum, component) => sum + component.max_points, 0) || 1;

  return (
    <div className={cx(styles.root, className)} data-eligible={eligible}>
      <div className={styles.head}>
        <span className={styles.headLabel}>{t('ui.score.total')}</span>
        {eligible && score !== null && score !== undefined ? (
          <span className={styles.total}>
            {fmt.integer(score)}
            <span className={styles.totalMax}>{t('ui.score.of', { max: fmt.integer(maxScore) })}</span>
          </span>
        ) : (
          <NoData hatch label={eligible ? t('ui.noData') : t('ui.score.notEligible')} />
        )}
      </div>
      {!eligible && notEligibleReason ? <p className={styles.reason}>{notEligibleReason}</p> : null}

      <div className={styles.bar} aria-hidden="true">
        {components.map((component) => (
          <span
            key={component.key}
            className={styles.segment}
            style={{ flexGrow: component.max_points / totalMax, flexBasis: 0 }}
          >
            <span
              className={styles.fill}
              style={{ width: `${Math.max(0, Math.min(1, component.points / (component.max_points || 1))) * 100}%` }}
            />
          </span>
        ))}
      </div>

      <ol className={styles.list} aria-label={t('ui.score.summary')}>
        {components.map((component) => {
          const label = t.dynamic(`state.scoreComponent.${component.key}`, undefined, component.label);
          return (
            <li key={component.key} className={styles.item}>
              <div className={styles.row}>
                <span className={styles.label}>{label}</span>
                <span className={styles.track} aria-hidden="true">
                  <span
                    className={styles.fill}
                    style={{ width: `${Math.max(0, Math.min(1, component.points / (component.max_points || 1))) * 100}%` }}
                  />
                </span>
                <span className={styles.points}>
                  <span aria-hidden="true">
                    {fmt.integer(component.points)}
                    <span className={styles.pointsMax}> / {fmt.integer(component.max_points)}</span>
                  </span>
                  <span className="np-visually-hidden">
                    {t('ui.score.points', {
                      points: fmt.integer(component.points),
                      max: fmt.integer(component.max_points),
                    })}
                  </span>
                </span>
              </div>
              {compact ? null : <p className={styles.explanation}>{component.explanation}</p>}
            </li>
          );
        })}
      </ol>
    </div>
  );
}

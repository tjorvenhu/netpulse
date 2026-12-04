'use client';

import type { NeedLevel as NeedLevelValue } from '@netpulse/api-client';
import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import styles from './Levels.module.css';

export interface NeedLevelProps {
  /** How much a place or network needs more nodes: none, low, medium, high, critical. */
  level: NeedLevelValue;
  markOnly?: boolean;
  className?: string;
}

const STEPS: Record<NeedLevelValue, number> = { none: 0, low: 1, medium: 2, high: 3, critical: 4 };

/**
 * The need for coverage at a place or in a network. Four squares in a row, as many filled as
 * the level, plus the word. Deliberately without a status color: a gap in coverage is not an
 * outage.
 */
export function NeedLevel({ level, markOnly, className }: NeedLevelProps) {
  const t = useSharedT();
  const steps = STEPS[level] ?? 0;
  const word = t.dynamic(`state.need.${level}`, undefined, level);
  return (
    <span className={cx(styles.root, className)} data-need={level}>
      <svg
        className={styles.squares}
        viewBox="0 0 27 6"
        focusable="false"
        {...(markOnly ? { role: 'img', 'aria-label': word } : { 'aria-hidden': true })}
      >
        {[0, 1, 2, 3].map((index) => (
          <rect
            key={index}
            x={index * 7 + 0.5}
            y="0.5"
            width="5"
            height="5"
            className={index < steps ? styles.squareOn : styles.squareOff}
          />
        ))}
      </svg>
      {markOnly ? null : <span>{word}</span>}
    </span>
  );
}

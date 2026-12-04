'use client';

import type { Severity } from '@netpulse/api-client/types';
import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import styles from './Levels.module.css';

export interface SeverityTagProps {
  severity: Severity;
  /** Hide the word and keep it as the accessible name. For narrow table columns. */
  markOnly?: boolean;
  className?: string;
}

const LEVEL: Record<Severity, number> = {
  informational: 1,
  minor: 2,
  moderate: 3,
  major: 4,
  critical: 5,
};

/**
 * Severity of an incident: five rising bars, as many filled as the level, plus the word.
 * The count of bars carries the level without color.
 */
export function SeverityTag({ severity, markOnly, className }: SeverityTagProps) {
  const t = useSharedT();
  const level = LEVEL[severity] ?? 1;
  const word = t.dynamic(`state.severity.${severity}`, undefined, severity);
  return (
    <span className={cx(styles.root, className)} data-severity={severity}>
      <svg
        className={styles.bars}
        viewBox="0 0 17 10"
        focusable="false"
        {...(markOnly ? { role: 'img', 'aria-label': word } : { 'aria-hidden': true })}
      >
        {[0, 1, 2, 3, 4].map((index) => (
          <rect
            key={index}
            x={index * 3.5}
            y={8 - index * 2}
            width="2.5"
            height={2 + index * 2}
            className={index < level ? styles.on : styles.off}
          />
        ))}
      </svg>
      {markOnly ? null : <span>{word}</span>}
    </span>
  );
}

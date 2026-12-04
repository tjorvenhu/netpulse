import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import styles from './Tag.module.css';

export type TagTone = 'neutral' | 'accent' | 'info' | 'warn' | 'crit';

export interface TagProps {
  children: ReactNode;
  /** neutral unless the tag itself carries a meaning from the color rules of the concept. */
  tone?: TagTone;
  /** Technical value (version, network type code, tag key): set in mono. */
  mono?: boolean;
  size?: 'sm' | 'md';
  className?: string;
  title?: string;
}

/**
 * A short label on a thing: a node tag, a version, "anycast", "IPv6". A rectangle with a
 * hairline, not a pill. Use it for values that are labels by nature, not to decorate words.
 */
export function Tag({ children, tone = 'neutral', mono, size = 'md', className, title }: TagProps) {
  return (
    <span className={cx(styles.tag, styles[tone], styles[size], mono && styles.mono, className)} title={title}>
      {children}
    </span>
  );
}

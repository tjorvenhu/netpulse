import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import styles from './TopBar.module.css';

export interface TopBarProps {
  /** Left: menu button on small screens, breadcrumb or page context. */
  start?: ReactNode;
  /** Middle: the global search trigger. */
  center?: ReactNode;
  /** Right: platform state, locale switch, account menu. */
  end?: ReactNode;
  className?: string;
}

/** The 52 px bar above the content of the operations center. A header landmark with three slots. */
export function TopBar({ start, center, end, className }: TopBarProps) {
  return (
    <header className={cx(styles.bar, className)}>
      <div className={styles.start}>{start}</div>
      {center ? <div className={styles.center}>{center}</div> : null}
      <div className={styles.end}>{end}</div>
    </header>
  );
}

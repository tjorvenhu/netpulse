import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import styles from './Kbd.module.css';

export interface KbdProps {
  /** One key: `<Kbd>Esc</Kbd>`. */
  children?: ReactNode;
  /** Keys pressed together or in a row: `<Kbd keys={['Ctrl', 'K']} />`. */
  keys?: string[];
  className?: string;
}

/** A key of the keyboard, for shortcut hints. */
export function Kbd({ children, keys, className }: KbdProps) {
  if (keys && keys.length > 0) {
    return (
      <span className={cx(styles.sequence, className)}>
        {keys.map((key, index) => (
          <kbd key={`${index}-${key}`} className={styles.kbd}>
            {key}
          </kbd>
        ))}
      </span>
    );
  }
  return <kbd className={cx(styles.kbd, className)}>{children}</kbd>;
}

import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { DemoTag } from '../Demo/DemoTag';
import styles from './PageHeader.module.css';

export interface PageHeaderProps {
  title: ReactNode;
  /** One line that says what the page shows. */
  description?: ReactNode;
  /** Buttons at the right end of the title line. */
  actions?: ReactNode;
  /** A line under the description: Freshness, CoverageLine, a count. */
  meta?: ReactNode;
  /** Pass `meta?.demo` of the primary request of the page. */
  demo?: boolean | undefined;
  className?: string;
}

/** The header line of a page: title, one-line description, actions. Renders the h1. */
export function PageHeader({ title, description, actions, meta, demo, className }: PageHeaderProps) {
  return (
    <header className={cx(styles.header, className)}>
      <div className={styles.text}>
        <h1 className={styles.title}>
          {title}
          {demo ? <DemoTag className={styles.demo} /> : null}
        </h1>
        {description ? <p className={styles.description}>{description}</p> : null}
        {meta ? <div className={styles.meta}>{meta}</div> : null}
      </div>
      {actions ? <div className={styles.actions}>{actions}</div> : null}
    </header>
  );
}

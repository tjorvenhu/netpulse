import { useId, type ReactNode } from 'react';

import { cx } from '../../utils/cx';
import styles from './Section.module.css';

export interface SectionProps {
  title: ReactNode;
  /** A number set next to the title, e.g. the count of open incidents. */
  count?: ReactNode;
  /** Right end of the title line: a link, a Freshness, a DemoTag. */
  aside?: ReactNode;
  /** One sentence under the title. */
  description?: ReactNode;
  /** Heading level. Default 2. */
  level?: 2 | 3 | 4;
  children?: ReactNode;
  className?: string;
  id?: string;
}

/**
 * Opens a part of a page with the signature rule: a hairline with a short brighter tick at its
 * left end, then the title. Sections structure a page without boxes.
 */
export function Section({
  title,
  count,
  aside,
  description,
  level = 2,
  children,
  className,
  id,
}: SectionProps) {
  const generatedId = useId();
  const headingId = `${id ?? generatedId}-title`;
  const Heading = `h${level}` as 'h2' | 'h3' | 'h4';
  return (
    <section className={cx(styles.section, className)} aria-labelledby={headingId} id={id}>
      <div className={styles.rule} aria-hidden="true" />
      <header className={styles.head}>
        <Heading className={styles.title} id={headingId}>
          {title}
          {count !== undefined && count !== null ? <span className={styles.count}>{count}</span> : null}
        </Heading>
        {aside ? <div className={styles.aside}>{aside}</div> : null}
      </header>
      {description ? <p className={styles.description}>{description}</p> : null}
      {children}
    </section>
  );
}

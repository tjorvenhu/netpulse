import { useId, type ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { DemoTag } from '../Demo/DemoTag';
import styles from './Panel.module.css';

export interface PanelProps {
  title?: ReactNode;
  /**
   * Heading level of the title. Default 3, for a panel inside a Section. A panel that follows
   * the page title directly takes 2, so the outline has no gap.
   */
  level?: 2 | 3 | 4;
  /** Right end of the head: Freshness, range switch, a link. */
  aside?: ReactNode;
  /** Bottom line, usually the CoverageLine of the aggregate shown. */
  footer?: ReactNode;
  /** Marks the panel as fed by demo fixtures. Pass `meta?.demo`. */
  demo?: boolean | undefined;
  /** Padding around the content. Turn off for tables and charts that go edge to edge. */
  padded?: boolean;
  /** Sets aria-busy while the content loads. */
  busy?: boolean;
  children?: ReactNode;
  className?: string;
  id?: string;
}

/**
 * A surface for things that are tables or figures: one step above the page background, a
 * hairline border, small radius. Not a card for arbitrary content: text and key figures sit
 * directly on the page, separated by Section rules.
 */
export function Panel({
  title,
  level = 3,
  aside,
  footer,
  demo,
  padded = true,
  busy,
  children,
  className,
  id,
}: PanelProps) {
  const headingId = useId();
  const Heading = `h${level}` as 'h2' | 'h3' | 'h4';
  const hasHead = title !== undefined || aside !== undefined || demo;
  return (
    <section
      className={cx(styles.panel, className)}
      id={id}
      aria-busy={busy || undefined}
      {...(title !== undefined ? { 'aria-labelledby': headingId } : {})}
    >
      {hasHead ? (
        <header className={styles.head}>
          {title !== undefined ? (
            <Heading className={styles.title} id={headingId}>
              {title}
            </Heading>
          ) : (
            <span />
          )}
          <div className={styles.aside}>
            {aside}
            {demo ? <DemoTag /> : null}
          </div>
        </header>
      ) : null}
      <div className={cx(styles.body, padded && styles.padded)}>{children}</div>
      {footer ? <footer className={styles.footer}>{footer}</footer> : null}
    </section>
  );
}

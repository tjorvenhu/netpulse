'use client';

import { cx } from '../../utils/cx';
import { RouterLink } from '../Link/LinkProvider';
import { NoData } from '../Value/NoData';
import styles from './Labels.module.css';

export interface AsnLabelProps {
  /** Autonomous system number. null renders "no data". */
  asn: number | null | undefined;
  /** Name of the network, shown after the number. */
  name?: string | null;
  /** Links the label, e.g. to the network page. */
  href?: string;
  className?: string;
}

/** An autonomous system: "AS3320" in mono, then the name. */
export function AsnLabel({ asn, name, href, className }: AsnLabelProps) {
  if (asn === null || asn === undefined) return <NoData className={className} />;
  const content = (
    <>
      <span className={styles.code}>AS{asn}</span>
      {name ? <span className={styles.name}>{name}</span> : null}
    </>
  );
  if (href !== undefined) {
    return (
      <RouterLink href={href} className={cx(styles.label, styles.link, className)}>
        {content}
      </RouterLink>
    );
  }
  return <span className={cx(styles.label, className)}>{content}</span>;
}

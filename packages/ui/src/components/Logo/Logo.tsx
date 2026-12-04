'use client';

import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { RouterLink } from '../Link/LinkProvider';
import styles from './Logo.module.css';
import { PulseMark } from './PulseMark';

export interface LogoProps {
  /** The configured brand name (NETPULSE_BRAND_NAME). Never hard-coded. */
  name: string;
  size?: 'sm' | 'md' | 'lg';
  /** Links the logo, usually to "/". */
  href?: string;
  /** Only the mark, e.g. in the collapsed sidebar. The name stays as accessible text. */
  markOnly?: boolean;
  /** A word after the name in a quieter weight, e.g. "Operations". */
  suffix?: string;
  className?: string;
}

const MARK_SIZE = { sm: 16, md: 20, lg: 28 } as const;

/** The wordmark: the fixed pulse mark and the configured name. */
export function Logo({ name, size = 'md', href, markOnly, suffix, className }: LogoProps) {
  const t = useSharedT();
  const content = (
    <>
      <PulseMark size={MARK_SIZE[size]} />
      {markOnly ? (
        <span className="np-visually-hidden">{name}</span>
      ) : (
        <span className={styles.name}>
          {name}
          {suffix ? (
            <>
              {' '}
              <span className={styles.suffix}>{suffix}</span>
            </>
          ) : null}
        </span>
      )}
    </>
  );
  const classes = cx(styles.logo, styles[size], className);
  if (href !== undefined) {
    // The accessible name starts with the visible words, so voice control finds the link by them.
    const visible = suffix && !markOnly ? `${name} ${suffix}` : name;
    return (
      <RouterLink href={href} className={classes} aria-label={t('ui.logo.home', { brand: visible })}>
        {content}
      </RouterLink>
    );
  }
  return <span className={classes}>{content}</span>;
}

'use client';

import { useFormatters } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { NoData } from '../Value/NoData';
import styles from './Labels.module.css';

export interface CountryLabelProps {
  /** ISO 3166-1 alpha-2 code. null renders "no data". */
  code: string | null | undefined;
  /** Show the localized country name after the code. Default true. */
  showName?: boolean;
  className?: string;
}

/**
 * A country as its ISO code in mono plus its name in the active locale. No flag: flags are
 * emoji, they say things about borders that a measurement platform should not say, and they
 * do not render the same everywhere.
 */
export function CountryLabel({ code, showName = true, className }: CountryLabelProps) {
  const fmt = useFormatters();
  if (!code) return <NoData className={className} />;
  const upper = code.toUpperCase();
  const name = fmt.countryName(upper);
  // Node and the browser ship different ICU data ("Hong Kong SAR China" against "Hong Kong").
  // The browser's name wins without a hydration error.
  return (
    <span className={cx(styles.label, className)} title={showName ? undefined : name} suppressHydrationWarning>
      <span className={styles.code}>{upper}</span>
      {showName ? (
        <span className={styles.name} suppressHydrationWarning>
          {name}
        </span>
      ) : (
        <span className="np-visually-hidden" suppressHydrationWarning>
          {name}
        </span>
      )}
    </span>
  );
}

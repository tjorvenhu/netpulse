'use client';

import { LOCALE_NAMES, LOCALES, type Locale } from '@netpulse/i18n';
import { useLocale, useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import styles from './LocaleSwitch.module.css';

export interface LocaleSwitchProps {
  /**
   * Called with the chosen locale. The app stores it (writeLocaleCookie from @netpulse/i18n)
   * and refreshes the route so server components render in the new language.
   */
  onChange: (locale: Locale) => void;
  className?: string;
}

/**
 * Switches the interface language. The locales are shown as their codes in mono, the full
 * names are the accessible names. With two locales a pair of buttons is faster than a menu.
 */
export function LocaleSwitch({ onChange, className }: LocaleSwitchProps) {
  const t = useSharedT();
  const active = useLocale();
  return (
    <div className={cx(styles.group, className)} role="group" aria-label={t('ui.locale.label')}>
      {LOCALES.map((locale) => (
        <button
          key={locale}
          type="button"
          className={styles.option}
          lang={locale}
          aria-pressed={locale === active}
          title={LOCALE_NAMES[locale]}
          onClick={() => {
            if (locale !== active) onChange(locale);
          }}
        >
          <span aria-hidden="true">{locale.toUpperCase()}</span>
          <span className="np-visually-hidden">{LOCALE_NAMES[locale]}</span>
        </button>
      ))}
    </div>
  );
}

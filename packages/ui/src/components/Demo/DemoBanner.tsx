'use client';

import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import styles from './Demo.module.css';

export interface DemoBannerProps {
  className?: string;
}

/**
 * The persistent notice of demo mode. Sits above the navigation of both apps for as long as
 * NEXT_PUBLIC_NETPULSE_DEMO=1. It cannot be dismissed: invented numbers never appear unlabeled.
 */
export function DemoBanner({ className }: DemoBannerProps) {
  const t = useSharedT();
  return (
    <div className={cx(styles.banner, className)} role="status" data-demo-banner="true">
      <span className={styles.bannerHatch} aria-hidden="true" />
      <p className={styles.bannerText}>
        <strong className={styles.bannerTitle}>{t('ui.demo.bannerTitle')}</strong>
        <span>{t('ui.demo.bannerText')}</span>
      </p>
    </div>
  );
}

'use client';

import { useFormatters } from '@netpulse/i18n/react';
import { Banner, Button, RecoveryCodeList } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';

/**
 * Recovery codes that were just created. The server shows them once, so the block offers a
 * download and a copy before the person confirms that they stored them.
 */
export function RecoveryCodes({
  codes,
  notice,
  brand,
  onDone,
  showTitle = true,
}: {
  codes: string[];
  /** What just happened, e.g. "Second factor turned on." */
  notice: string;
  brand: string;
  onDone: () => void;
  /** Off inside a dialog whose title already names the codes. */
  showTitle?: boolean;
}) {
  const t = useT();
  const fmt = useFormatters();

  return (
    <div className={styles.block}>
      <Banner tone="ok">{notice}</Banner>
      {showTitle ? <h3 className={styles.subhead}>{t('account.security.recoveryTitle')}</h3> : null}
      <p className={styles.text}>{t('account.security.recoveryText')}</p>
      <RecoveryCodeList
        codes={codes}
        fileHeading={t('account.security.recoveryFile', { brand, date: fmt.date(new Date()) })}
        actions={
          <Button variant="primary" onPress={onDone}>
            {t('account.security.recoveryDone')}
          </Button>
        }
      />
    </div>
  );
}

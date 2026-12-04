'use client';

import { Download } from 'lucide-react';

import { useFormatters } from '@netpulse/i18n/react';
import { Banner, Button, CopyButton, downloadText } from '@netpulse/ui';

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

  const download = () => {
    const head = t('account.security.recoveryFile', { brand, date: fmt.date(new Date()) });
    downloadText(
      'recovery-codes.txt',
      `${head}\n\n${codes.join('\n')}\n`,
      'text/plain;charset=utf-8',
    );
  };

  return (
    <div className={styles.block}>
      <Banner tone="ok">{notice}</Banner>
      {showTitle ? <h3 className={styles.subhead}>{t('account.security.recoveryTitle')}</h3> : null}
      <p className={styles.text}>{t('account.security.recoveryText')}</p>
      <ul className={styles.codes} aria-label={t('account.security.recoveryTitle')}>
        {codes.map((entry) => (
          <li key={entry}>{entry}</li>
        ))}
      </ul>
      <div className={styles.actions}>
        <Button variant="secondary" iconStart={<Download aria-hidden="true" />} onPress={download}>
          {t('account.security.recoveryDownload')}
        </Button>
        <CopyButton
          value={codes.join('\n')}
          label={t('account.security.recoveryTitle')}
          size="md"
        />
        <Button variant="primary" onPress={onDone}>
          {t('account.security.recoveryDone')}
        </Button>
      </div>
    </div>
  );
}

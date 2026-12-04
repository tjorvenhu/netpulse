'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { Download } from 'lucide-react';
import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { Button } from '../Button/Button';
import { CopyButton } from '../Copy/CopyButton';
import { downloadText } from '../DataTable/csv';
import styles from './SecondFactor.module.css';

export interface RecoveryCodeListProps {
  codes: string[];
  /** First line of the downloaded file: whose codes, created when. */
  fileHeading: string;
  /** Default "recovery-codes.txt". */
  fileName?: string;
  /** Further buttons after download and copy, e.g. the confirmation that the codes are stored. */
  actions?: ReactNode;
  className?: string;
}

/**
 * Recovery codes that were just created. The server shows them once, so the list offers a
 * download and a copy. The words around it (what happened, where to keep them) belong to the app.
 */
export function RecoveryCodeList({
  codes,
  fileHeading,
  fileName = 'recovery-codes.txt',
  actions,
  className,
}: RecoveryCodeListProps) {
  const t = useSharedT();
  const download = () => {
    downloadText(fileName, `${fileHeading}\n\n${codes.join('\n')}\n`, 'text/plain;charset=utf-8');
  };
  return (
    <div className={cx(styles.recovery, className)}>
      <ul className={styles.codes} aria-label={t('ui.secondFactor.codes')}>
        {codes.map((code) => (
          <li key={code}>{code}</li>
        ))}
      </ul>
      <div className={styles.actions}>
        <Button variant="secondary" iconStart={<Download aria-hidden="true" />} onPress={download}>
          {t('ui.secondFactor.download')}
        </Button>
        <CopyButton value={codes.join('\n')} label={t('ui.secondFactor.copyCodes')} size="md" />
        {actions}
      </div>
    </div>
  );
}

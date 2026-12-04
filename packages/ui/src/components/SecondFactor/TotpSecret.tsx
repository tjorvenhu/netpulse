'use client';

import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { CodeBlock } from '../Copy/CodeBlock';
import { CopyButton } from '../Copy/CopyButton';
import { Link } from '../Link/Link';
import styles from './SecondFactor.module.css';

export interface TotpSecretProps {
  /** Base32 key of the authenticator app. */
  secret: string;
  /** The otpauth:// URI with the same key. */
  uri: string;
  className?: string;
}

/** The key in groups of four, easier to type into an app by hand. */
export function groupKey(secret: string): string[] {
  return secret.match(/.{1,4}/g) ?? [secret];
}

/**
 * What an authenticator app needs to add an account: the key to type, the setup link to copy,
 * and the link that opens the app on a phone.
 */
export function TotpSecret({ secret, uri, className }: TotpSecretProps) {
  const t = useSharedT();
  return (
    <div className={cx(styles.totp, className)}>
      <div className={styles.key} role="group" aria-label={t('ui.secondFactor.key')}>
        {groupKey(secret).map((group, index) => (
          <span key={`${group}-${index}`}>{group}</span>
        ))}
        <CopyButton value={secret} label={t('ui.secondFactor.copyKey')} />
      </div>
      <CodeBlock code={uri} title={t('ui.secondFactor.link')} wrap />
      <Link href={uri}>{t('ui.secondFactor.openApp')}</Link>
    </div>
  );
}

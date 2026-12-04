'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { X } from 'lucide-react';
import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { IconButton } from '../IconButton/IconButton';
import styles from './Banner.module.css';
import { ToneIcon, type MessageTone } from './ToneIcon';

export type BannerTone = MessageTone;

export interface BannerProps {
  tone?: BannerTone;
  /** One short line in medium weight. */
  title?: string;
  /** The message: what is the case, since when, what the reader can do. */
  children: ReactNode;
  /** Buttons or links on the right, e.g. "Review" or "Try again". */
  actions?: ReactNode;
  /** Shows a dismiss button. Leave it out for messages that stay until their cause is gone. */
  onDismiss?: () => void;
  className?: string;
}

/**
 * A message inside the page: above a table, at the top of a form, in a section. For feedback
 * on an action use a toast.
 */
export function Banner({ tone = 'neutral', title, children, actions, onDismiss, className }: BannerProps) {
  const t = useSharedT();
  return (
    <div
      className={cx(styles.banner, styles[tone], className)}
      role={tone === 'crit' ? 'alert' : 'status'}
      data-tone={tone}
    >
      <ToneIcon tone={tone} className={styles.icon} />
      <div className={styles.text}>
        {title ? <p className={styles.title}>{title}</p> : null}
        <div>{children}</div>
      </div>
      {actions ? <div className={styles.actions}>{actions}</div> : null}
      {onDismiss ? (
        <IconButton
          label={t('controls.banner.dismiss')}
          size="sm"
          className={styles.dismiss}
          onPress={onDismiss}
        >
          <X />
        </IconButton>
      ) : null}
    </div>
  );
}

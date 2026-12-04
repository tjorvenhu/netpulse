'use client';

import type { Problem } from '@netpulse/api-client/types';
import { useSharedT } from '@netpulse/i18n/react';
import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { Button } from '../Button/Button';
import styles from './States.module.css';

export interface ErrorStateProps {
  /**
   * The problem document of the failed request (ApiError.problem). Its `detail` is shown as the
   * explanation, so a 503 of the API reaches the reader in the words of the server.
   */
  problem?: Problem | null | undefined;
  title?: string;
  /** Overrides the explanation derived from the problem. */
  description?: ReactNode;
  /** Shows a "Try again" button. */
  onRetry?: (() => void) | undefined;
  /** Replaces the retry button, e.g. a link to the sign-in page. */
  action?: ReactNode;
  compact?: boolean;
  className?: string;
}

/** Shown where a request failed. Says what failed, in which way, and offers the next step. */
export function ErrorState({
  problem,
  title,
  description,
  onRetry,
  action,
  compact,
  className,
}: ErrorStateProps) {
  const t = useSharedT();
  const byCode = problem ? t.dynamic(`ui.error.${problem.code}`, undefined, '') : '';
  // The detail of a rate limit is one fixed English sentence: the dictionary says the same in the
  // language of the reader.
  const detail = problem?.code === 'rate_limited' ? '' : problem?.detail;
  const explanation = description ?? (detail || byCode || t('ui.error.generic'));

  return (
    <div
      className={cx(styles.state, compact && styles.compact, className)}
      data-kind="error"
      role="alert"
    >
      <svg className={styles.errorMark} viewBox="0 0 12 12" aria-hidden="true" focusable="false">
        <path d="M6 0.8 11.2 6 6 11.2 0.8 6Z" fill="none" stroke="currentColor" strokeWidth="1.25" />
        <path d="M6 3.4V6.6M6 8.3V8.5" stroke="currentColor" strokeWidth="1.25" strokeLinecap="round" />
      </svg>
      <div className={styles.text}>
        <p className={styles.title}>{title ?? t('ui.error.title')}</p>
        <p className={styles.description}>{explanation}</p>
        {problem && problem.status > 0 ? (
          <p className={styles.code}>
            {t('ui.error.code', { code: problem.code, status: problem.status })}
          </p>
        ) : null}
      </div>
      {action ?? (onRetry ? (
        <div className={styles.action}>
          <Button size="sm" onPress={onRetry}>
            {t('common.retry')}
          </Button>
        </div>
      ) : null)}
    </div>
  );
}

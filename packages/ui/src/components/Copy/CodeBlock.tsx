'use client';

import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import styles from './CodeBlock.module.css';
import { CopyButton } from './CopyButton';

export interface CodeBlockProps {
  code: string;
  /** Shown as a small label in the head, e.g. "bash", "docker compose". */
  language?: string;
  /** A title for the head, e.g. a file name. */
  title?: string;
  /** Copy button. Default true. */
  copy?: boolean;
  /** Wrap long lines instead of scrolling sideways. */
  wrap?: boolean;
  className?: string;
}

/** A block of code or a command in mono, with a copy button. */
export function CodeBlock({ code, language, title, copy = true, wrap, className }: CodeBlockProps) {
  const t = useSharedT();
  const hasHead = Boolean(title || language);
  return (
    <figure className={cx(styles.block, className)}>
      {hasHead ? (
        <figcaption className={styles.head}>
          <span className={styles.title}>{title ?? ''}</span>
          {language ? <span className={styles.language}>{language}</span> : null}
        </figcaption>
      ) : null}
      <div className={styles.body}>
        {/* Scrollable regions must be reachable by keyboard. */}
        {/* eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex */}
        <pre className={cx(styles.pre, wrap && styles.wrap)} tabIndex={0} aria-label={title ?? t('ui.code.label')}>
          <code>{code}</code>
        </pre>
        {copy ? (
          <div className={styles.copy}>
            <CopyButton value={code} />
          </div>
        ) : null}
      </div>
    </figure>
  );
}

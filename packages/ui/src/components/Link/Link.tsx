'use client';

import type { AnchorHTMLAttributes, ReactNode, Ref } from 'react';

import { cx } from '../../utils/cx';
import styles from './Link.module.css';
import { RouterLink } from './LinkProvider';

export interface LinkProps extends Omit<AnchorHTMLAttributes<HTMLAnchorElement>, 'href'> {
  href: string;
  /**
   * inline: underlined accent link inside text (default).
   * quiet: text colored, underline on hover. For names in tables and lists.
   * plain: no styling, for composing (rows, nav entries).
   */
  variant?: 'inline' | 'quiet' | 'plain';
  /** Technical value (ASN, prefix, id): set in mono. */
  mono?: boolean;
  children: ReactNode;
  ref?: Ref<HTMLAnchorElement>;
}

/** A link. Internal hrefs go through the app router, external ones open with rel="noreferrer". */
export function Link({ href, variant = 'inline', mono, className, children, ...rest }: LinkProps) {
  return (
    <RouterLink
      href={href}
      className={cx(styles.link, styles[variant], mono && styles.mono, className)}
      {...rest}
    >
      {children}
    </RouterLink>
  );
}

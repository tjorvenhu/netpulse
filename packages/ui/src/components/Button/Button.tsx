'use client';

import type { ReactNode, Ref } from 'react';
import { Button as AriaButton, type ButtonProps as AriaButtonProps } from 'react-aria-components';

import { cx } from '../../utils/cx';
import { RouterLink } from '../Link/LinkProvider';
import styles from './Button.module.css';

export type ButtonVariant = 'primary' | 'secondary' | 'outline' | 'ghost' | 'danger';
export type ButtonSize = 'sm' | 'md' | 'lg';

export interface ButtonProps
  extends Omit<AriaButtonProps, 'children' | 'className' | 'style' | 'isPending'> {
  /**
   * primary: the one main action of a view. secondary: everything else. outline: accent
   * outline, used once per surface (e.g. "Join network"). ghost: toolbar and inline actions.
   * danger: destructive, always behind a ConfirmDialog.
   */
  variant?: ButtonVariant;
  size?: ButtonSize;
  /** Shows the pulse indicator and blocks presses. The button keeps its width and focus. */
  loading?: boolean;
  /** Icon before the label, e.g. `<Plus />` from lucide-react. */
  iconStart?: ReactNode;
  iconEnd?: ReactNode;
  /** Renders a link that looks like a button. */
  href?: string;
  fullWidth?: boolean;
  className?: string;
  children: ReactNode;
  ref?: Ref<HTMLButtonElement>;
}

export function Button({
  variant = 'secondary',
  size = 'md',
  loading = false,
  iconStart,
  iconEnd,
  href,
  fullWidth,
  className,
  children,
  ref,
  ...rest
}: ButtonProps) {
  const classes = cx(
    styles.button,
    styles[variant],
    styles[size],
    fullWidth && styles.fullWidth,
    className,
  );
  const content = (
    <>
      {iconStart ? (
        <span className={styles.icon} aria-hidden="true">
          {iconStart}
        </span>
      ) : null}
      <span className={styles.label}>{children}</span>
      {iconEnd ? (
        <span className={styles.icon} aria-hidden="true">
          {iconEnd}
        </span>
      ) : null}
      {loading ? <span className={styles.pulse} aria-hidden="true" /> : null}
    </>
  );

  if (href !== undefined && !rest.isDisabled) {
    return (
      <RouterLink href={href} className={classes}>
        {content}
      </RouterLink>
    );
  }

  return (
    <AriaButton
      {...rest}
      ref={ref}
      isPending={loading}
      className={classes}
      data-loading={loading || undefined}
    >
      {content}
    </AriaButton>
  );
}

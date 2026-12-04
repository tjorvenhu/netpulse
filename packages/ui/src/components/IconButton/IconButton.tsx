'use client';

import type { ReactNode, Ref } from 'react';
import { Button as AriaButton, type ButtonProps as AriaButtonProps } from 'react-aria-components';

import { cx } from '../../utils/cx';
import styles from './IconButton.module.css';

export interface IconButtonProps
  extends Omit<AriaButtonProps, 'children' | 'className' | 'style' | 'aria-label'> {
  /** Required: an icon alone says nothing to a screen reader. */
  label: string;
  /** The icon, e.g. `<X />` from lucide-react. */
  children: ReactNode;
  size?: 'sm' | 'md' | 'lg';
  variant?: 'ghost' | 'secondary';
  /** Marks a toggled-on state (e.g. an open panel). */
  active?: boolean;
  className?: string;
  ref?: Ref<HTMLButtonElement>;
}

/** A square button with only an icon. Pair it with a Tooltip when the meaning is not obvious. */
export function IconButton({
  label,
  children,
  size = 'md',
  variant = 'ghost',
  active,
  className,
  ref,
  ...rest
}: IconButtonProps) {
  return (
    <AriaButton
      {...rest}
      ref={ref}
      aria-label={label}
      className={cx(styles.button, styles[size], styles[variant], className)}
      data-active={active || undefined}
    >
      {children}
    </AriaButton>
  );
}

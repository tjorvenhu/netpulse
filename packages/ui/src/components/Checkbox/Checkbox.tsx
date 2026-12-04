'use client';

import { Check, Minus } from 'lucide-react';
import type { ReactNode } from 'react';
import { CheckboxButton, CheckboxField } from 'react-aria-components';

import { cx } from '../../utils/cx';
import styles from './Checkbox.module.css';

export interface CheckboxProps {
  isSelected?: boolean;
  defaultSelected?: boolean;
  /** Some, not all: the box shows a dash. Used by "select all" over a partial selection. */
  isIndeterminate?: boolean;
  onChange?: (selected: boolean) => void;
  isDisabled?: boolean;
  isInvalid?: boolean;
  /** The label next to the box. Without it, set `aria-label`. */
  children?: ReactNode;
  'aria-label'?: string;
  size?: 'sm' | 'md';
  className?: string;
  name?: string;
  value?: string;
}

/** A box that is checked, unchecked or partly checked. */
export function Checkbox({ children, size = 'md', className, ...rest }: CheckboxProps) {
  return (
    <CheckboxField {...rest} className={cx(styles.field, className)}>
      <CheckboxButton className={cx(styles.checkbox, styles[size])}>
        {({ isSelected, isIndeterminate }) => (
          <>
            <span className={styles.box} aria-hidden="true">
              {isIndeterminate ? <Minus /> : isSelected ? <Check /> : null}
            </span>
            {children ? <span>{children}</span> : null}
          </>
        )}
      </CheckboxButton>
    </CheckboxField>
  );
}

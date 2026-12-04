'use client';

import type { ReactNode } from 'react';
import { SwitchButton, SwitchField, Text } from 'react-aria-components';

import { cx } from '../../utils/cx';
import styles from './Switch.module.css';

export interface SwitchProps {
  isSelected?: boolean;
  defaultSelected?: boolean;
  onChange?: (selected: boolean) => void;
  isDisabled?: boolean;
  /** The label next to the switch. Without it, set `aria-label`. */
  children?: ReactNode;
  'aria-label'?: string;
  /** A second, dimmer line under the label: what turning it on does. */
  description?: ReactNode;
  className?: string;
  name?: string;
  value?: string;
}

/** Turns one setting on or off. The change applies at once, without a save button. */
export function Switch({ children, description, className, ...rest }: SwitchProps) {
  return (
    <SwitchField {...rest} className={cx(styles.field, className)}>
      <SwitchButton className={styles.switch}>
        <span className={styles.track} aria-hidden="true">
          <span className={styles.thumb} />
        </span>
        {children ? <span>{children}</span> : null}
      </SwitchButton>
      {description ? (
        <Text slot="description" className={styles.description}>
          {description}
        </Text>
      ) : null}
    </SwitchField>
  );
}

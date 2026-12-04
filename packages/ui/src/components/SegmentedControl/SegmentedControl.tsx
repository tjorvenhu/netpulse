'use client';

import type { ReactNode } from 'react';
import { ToggleButton, ToggleButtonGroup } from 'react-aria-components';

import { cx } from '../../utils/cx';
import styles from './SegmentedControl.module.css';

export interface SegmentOption<K extends string = string> {
  id: K;
  label: string;
  icon?: ReactNode;
  disabled?: boolean;
}

export interface SegmentedControlProps<K extends string = string> {
  options: SegmentOption<K>[];
  value: K;
  onChange: (value: K) => void;
  /** Says what the segments switch, e.g. "Time range". */
  'aria-label': string;
  size?: 'sm' | 'md';
  isDisabled?: boolean;
  className?: string;
}

/**
 * Switches between a few views of the same data (time range, unit, layer). Exactly one
 * segment is selected at any time.
 */
export function SegmentedControl<K extends string = string>({
  options,
  value,
  onChange,
  size = 'md',
  isDisabled,
  className,
  'aria-label': ariaLabel,
}: SegmentedControlProps<K>) {
  return (
    <ToggleButtonGroup
      aria-label={ariaLabel}
      selectionMode="single"
      disallowEmptySelection
      selectedKeys={[value]}
      onSelectionChange={(keys) => {
        const [next] = keys;
        if (next !== undefined && next !== value) onChange(next as K);
      }}
      isDisabled={isDisabled ?? false}
      className={cx(styles.group, styles[size], className)}
    >
      {options.map((option) => (
        <ToggleButton
          key={option.id}
          id={option.id}
          isDisabled={option.disabled ?? false}
          className={styles.segment}
        >
          {option.icon}
          {option.label}
        </ToggleButton>
      ))}
    </ToggleButtonGroup>
  );
}

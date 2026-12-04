'use client';

import type { ReactNode } from 'react';
import {
  RadioButton,
  RadioField,
  RadioGroup as AriaRadioGroup,
  Text,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import {
  FieldDescription,
  FieldErrorMessage,
  FieldLabel,
  resolveInvalid,
} from '../Input/Field';
import styles from './RadioGroup.module.css';

export interface RadioOption<K extends string = string> {
  id: K;
  label: string;
  /** A second, dimmer line under the label. */
  description?: string;
  disabled?: boolean;
}

export interface RadioGroupProps<K extends string = string> {
  /** Visible label above the group. Without it, set `aria-label`. */
  label?: string;
  'aria-label'?: string;
  options: RadioOption<K>[];
  value?: K | null;
  defaultValue?: K;
  onChange?: (value: K) => void;
  orientation?: 'vertical' | 'horizontal';
  description?: ReactNode;
  /** Shown while the group is invalid. A group with an error message counts as invalid. */
  errorMessage?: ReactNode;
  isInvalid?: boolean;
  isDisabled?: boolean;
  isRequired?: boolean;
  name?: string;
  className?: string;
}

/** Picks one of a few options that are all visible. For more than about five, use Select. */
export function RadioGroup<K extends string = string>({
  label,
  options,
  onChange,
  orientation = 'vertical',
  description,
  errorMessage,
  isInvalid,
  isRequired,
  className,
  ...rest
}: RadioGroupProps<K>) {
  return (
    <AriaRadioGroup
      {...rest}
      className={cx(styles.group, className)}
      orientation={orientation}
      onChange={(next) => onChange?.(next as K)}
      isRequired={isRequired ?? false}
      isInvalid={resolveInvalid(isInvalid, errorMessage)}
    >
      {label ? <FieldLabel isRequired={isRequired}>{label}</FieldLabel> : null}
      <div className={styles.options}>
        {options.map((option) => (
          <RadioField
            key={option.id}
            value={option.id}
            isDisabled={option.disabled ?? false}
            className={styles.field}
          >
            <RadioButton className={styles.radio}>
              <span className={styles.mark} aria-hidden="true" />
              <span>{option.label}</span>
            </RadioButton>
            {option.description ? (
              <Text slot="description" className={styles.description}>
                {option.description}
              </Text>
            ) : null}
          </RadioField>
        ))}
      </div>
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <FieldErrorMessage>{errorMessage}</FieldErrorMessage>
    </AriaRadioGroup>
  );
}

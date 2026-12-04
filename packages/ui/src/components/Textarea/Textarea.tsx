'use client';

import type { FocusEvent, ReactNode, Ref } from 'react';
import { TextArea as AriaTextArea, TextField } from 'react-aria-components';

import { cx } from '../../utils/cx';
import {
  FieldDescription,
  FieldErrorMessage,
  FieldLabel,
  fieldStyles,
  resolveInvalid,
} from '../Input/Field';
import styles from './Textarea.module.css';

export interface TextareaProps {
  /** Visible label above the field. Without it, set `aria-label`. */
  label?: string;
  'aria-label'?: string;
  description?: ReactNode;
  /** Shown while the field is invalid. A field with an error message counts as invalid. */
  errorMessage?: ReactNode;
  isInvalid?: boolean;
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
  placeholder?: string;
  name?: string;
  autoComplete?: string;
  /** Visible lines. The reader can drag the field taller. */
  rows?: number;
  /** Technical content (configuration, keys, queries): set in mono. */
  mono?: boolean;
  isRequired?: boolean;
  isDisabled?: boolean;
  isReadOnly?: boolean;
  autoFocus?: boolean;
  maxLength?: number;
  className?: string;
  inputRef?: Ref<HTMLTextAreaElement>;
  onBlur?: (event: FocusEvent<HTMLTextAreaElement>) => void;
}

/** A multi-line text field with label, help text and error message. */
export function Textarea({
  label,
  description,
  errorMessage,
  isInvalid,
  placeholder,
  rows = 4,
  mono,
  isRequired,
  className,
  inputRef,
  onBlur,
  ...rest
}: TextareaProps) {
  return (
    <TextField
      {...rest}
      className={cx(fieldStyles.field, className)}
      isRequired={isRequired ?? false}
      isInvalid={resolveInvalid(isInvalid, errorMessage)}
    >
      {label ? <FieldLabel isRequired={isRequired}>{label}</FieldLabel> : null}
      <AriaTextArea
        ref={inputRef}
        className={cx(styles.textarea, mono && styles.mono)}
        placeholder={placeholder}
        rows={rows}
        onBlur={onBlur}
      />
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <FieldErrorMessage>{errorMessage}</FieldErrorMessage>
    </TextField>
  );
}

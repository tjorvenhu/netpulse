'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { Eye, EyeOff, X } from 'lucide-react';
import { useRef, useState, type FocusEvent, type KeyboardEvent, type ReactNode, type Ref } from 'react';
import { Input as AriaInput, TextField, type TextFieldProps } from 'react-aria-components';

import { cx } from '../../utils/cx';
import { IconButton } from '../IconButton/IconButton';
import {
  FieldDescription,
  FieldErrorMessage,
  FieldLabel,
  fieldStyles,
  resolveInvalid,
  type ControlSize,
} from './Field';
import styles from './Input.module.css';

export interface InputProps {
  /** Visible label above the field. Without it, set `aria-label`. */
  label?: string;
  'aria-label'?: string;
  /** Help text under the field. */
  description?: ReactNode;
  /** Shown while the field is invalid. A field with an error message counts as invalid. */
  errorMessage?: ReactNode;
  isInvalid?: boolean;
  value?: string;
  defaultValue?: string;
  onChange?: (value: string) => void;
  placeholder?: string;
  /** `password` adds a show and hide toggle. */
  type?: TextFieldProps['type'];
  name?: string;
  autoComplete?: string;
  /** Icon inside the field, before the text, e.g. `<Search />` from lucide-react. */
  iconStart?: ReactNode;
  /** Text or element after the value, e.g. a unit ("ms") or a Kbd hint. */
  suffix?: ReactNode;
  size?: ControlSize;
  /** Technical value (address, ASN, prefix, hash): set in mono. */
  mono?: boolean;
  /** Shows a clear button while the field holds a value. */
  clearable?: boolean;
  isRequired?: boolean;
  isDisabled?: boolean;
  isReadOnly?: boolean;
  autoFocus?: boolean;
  className?: string;
  inputRef?: Ref<HTMLInputElement>;
  inputMode?: TextFieldProps['inputMode'];
  maxLength?: number;
  pattern?: string;
  onBlur?: (event: FocusEvent<HTMLInputElement>) => void;
  onFocus?: (event: FocusEvent<HTMLInputElement>) => void;
  onKeyDown?: (event: KeyboardEvent<HTMLInputElement>) => void;
}

/** A single-line text field with label, help text and error message. */
export function Input({
  label,
  description,
  errorMessage,
  isInvalid,
  value,
  defaultValue,
  onChange,
  placeholder,
  type = 'text',
  iconStart,
  suffix,
  size = 'md',
  mono,
  clearable,
  isRequired,
  className,
  inputRef,
  onBlur,
  onFocus,
  onKeyDown,
  ...rest
}: InputProps) {
  const t = useSharedT();
  const [innerValue, setInnerValue] = useState(defaultValue ?? '');
  const [revealed, setRevealed] = useState(false);
  const controlRef = useRef<HTMLDivElement>(null);

  const current = value ?? innerValue;
  const isPassword = type === 'password';
  const interactive = !rest.isDisabled && !rest.isReadOnly;

  const handleChange = (next: string) => {
    if (value === undefined) setInnerValue(next);
    onChange?.(next);
  };

  return (
    <TextField
      {...rest}
      className={cx(fieldStyles.field, styles.field, className)}
      value={current}
      onChange={handleChange}
      type={isPassword && revealed ? 'text' : type}
      isRequired={isRequired ?? false}
      isInvalid={resolveInvalid(isInvalid, errorMessage)}
    >
      {label ? <FieldLabel isRequired={isRequired}>{label}</FieldLabel> : null}
      <div ref={controlRef} className={cx(styles.control, styles[size])}>
        {iconStart ? (
          <span className={styles.icon} aria-hidden="true">
            {iconStart}
          </span>
        ) : null}
        <AriaInput
          ref={inputRef}
          className={cx(styles.input, mono && styles.mono)}
          placeholder={placeholder}
          onBlur={onBlur}
          onFocus={onFocus}
          onKeyDown={onKeyDown}
        />
        {suffix ? <span className={styles.suffix}>{suffix}</span> : null}
        {clearable && interactive && current !== '' ? (
          <IconButton
            label={t('controls.input.clear')}
            size="sm"
            className={styles.adornButton}
            onPress={() => {
              handleChange('');
              controlRef.current?.querySelector('input')?.focus();
            }}
          >
            <X />
          </IconButton>
        ) : null}
        {isPassword && !rest.isDisabled ? (
          <IconButton
            label={t(revealed ? 'controls.input.hidePassword' : 'controls.input.showPassword')}
            size="sm"
            className={styles.adornButton}
            onPress={() => setRevealed((shown) => !shown)}
          >
            {revealed ? <EyeOff /> : <Eye />}
          </IconButton>
        ) : null}
      </div>
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <FieldErrorMessage>{errorMessage}</FieldErrorMessage>
    </TextField>
  );
}

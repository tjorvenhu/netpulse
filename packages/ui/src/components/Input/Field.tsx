'use client';

import type { ReactNode } from 'react';
import { FieldError, Label, Text } from 'react-aria-components';

import styles from './Field.module.css';

export type ControlSize = 'sm' | 'md' | 'lg';

/** The label above a field. Must sit inside a React Aria field component. */
export function FieldLabel({
  children,
  isRequired,
}: {
  children: ReactNode;
  isRequired?: boolean | undefined;
}) {
  return (
    <Label className={styles.label}>
      {children}
      {isRequired ? (
        <span className={styles.required} aria-hidden="true">
          *
        </span>
      ) : null}
    </Label>
  );
}

export function FieldDescription({ children }: { children: ReactNode }) {
  return (
    <Text slot="description" className={styles.description}>
      {children}
    </Text>
  );
}

/**
 * Renders only while the field is invalid. Without a message it shows the validation message
 * of the browser.
 */
export function FieldErrorMessage({ children }: { children?: ReactNode }) {
  return <FieldError className={styles.error}>{children ?? undefined}</FieldError>;
}

/** An explicit `isInvalid` wins. Otherwise a field with an error message is invalid. */
export function resolveInvalid(isInvalid: boolean | undefined, errorMessage: ReactNode): boolean {
  if (isInvalid !== undefined) return isInvalid;
  return errorMessage !== undefined && errorMessage !== null && errorMessage !== false && errorMessage !== '';
}

export { styles as fieldStyles };

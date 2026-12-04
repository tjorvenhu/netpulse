'use client';

import { useState, type FormEvent, type ReactNode } from 'react';

import { toApiError } from '@netpulse/api-client';
import { Banner, Button, Dialog, useToast } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './ops.module.css';
import { useOnChange } from './useOnChange';

export type FieldErrors = Record<string, string>;

export interface FormDialogProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  title: string;
  description?: ReactNode;
  submitLabel: string;
  size?: 'sm' | 'md' | 'lg';
  /**
   * Sends the form. Throw to keep the dialog open: an ApiError fills the field errors and the
   * message above the buttons, a FormCheck only the field errors.
   */
  onSubmit: () => Promise<unknown>;
  /** Receives the field errors of the server (key: JSON field name) and the empty object on retry. */
  onFieldErrors?: (errors: FieldErrors) => void;
  successMessage?: string;
  /** Stays disabled while the form cannot be sent. */
  isSubmitDisabled?: boolean;
  children: ReactNode;
}

/** Thrown by a form's own check before it sends. Carries the field errors to show. */
export class FormCheck extends Error {
  constructor(readonly errors: FieldErrors) {
    super('form check');
  }
}

/**
 * Dialog around a form of the operations center: Cancel and the submit button in the footer,
 * Enter sends, field errors of the server land at their fields, everything else above the
 * buttons. A click outside does not close it, so typed content is not lost.
 */
export function FormDialog({
  isOpen,
  onOpenChange,
  title,
  description,
  submitLabel,
  size = 'md',
  onSubmit,
  onFieldErrors,
  successMessage,
  isSubmitDisabled,
  children,
}: FormDialogProps) {
  const t = useT();
  const toast = useToast();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useOnChange(isOpen, (open) => {
    if (open) setError(null);
  });

  const submit = async (event?: FormEvent) => {
    event?.preventDefault();
    if (pending) return;
    setPending(true);
    setError(null);
    onFieldErrors?.({});
    try {
      await onSubmit();
      if (successMessage) toast.ok(successMessage);
      onOpenChange(false);
    } catch (cause) {
      if (cause instanceof FormCheck) {
        onFieldErrors?.(cause.errors);
      } else {
        const apiError = toApiError(cause);
        const fields = apiError.fieldErrors;
        onFieldErrors?.(fields);
        setError(apiError.problem.detail || t('ops.kit.failed'));
      }
    } finally {
      setPending(false);
    }
  };

  return (
    <Dialog
      isOpen={isOpen}
      onOpenChange={(open) => {
        if (!pending) onOpenChange(open);
      }}
      title={title}
      description={description}
      size={size}
      isDismissable={false}
      isKeyboardDismissDisabled={pending}
      footer={
        <>
          <Button variant="ghost" isDisabled={pending} onPress={() => onOpenChange(false)}>
            {t('common.cancel')}
          </Button>
          <Button
            variant="primary"
            loading={pending}
            isDisabled={isSubmitDisabled ?? false}
            onPress={() => void submit()}
          >
            {submitLabel}
          </Button>
        </>
      }
    >
      <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
        {children}
        {/* Enter in a single-line field sends the form. */}
        <button type="submit" hidden aria-hidden="true" tabIndex={-1} />
        {error ? (
          <Banner tone="crit" title={t('ops.kit.failed')}>
            {error}
          </Banner>
        ) : null}
      </form>
    </Dialog>
  );
}

'use client';

import { useState, type FormEvent, type ReactNode } from 'react';

import { toApiError, type Problem } from '@netpulse/api-client';
import { Banner, Button, Dialog } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './work.module.css';

export interface FormDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: ReactNode;
  /** The verb of the action, not "OK". */
  submitLabel: string;
  /** `danger` for actions that delete or cannot be undone. */
  tone?: 'primary' | 'danger';
  /**
   * Runs the action. Resolve to close the dialog. Throw (an ApiError, for example) to keep it
   * open: the problem is shown above the fields, and its field errors reach `children`.
   */
  onSubmit: () => Promise<void>;
  /** False while the form is not complete. */
  canSubmit?: boolean;
  /** The fields. As a function it receives the field errors of the last attempt. */
  children: ReactNode | ((errors: FieldErrors) => ReactNode);
  size?: 'sm' | 'md' | 'lg';
}

/** Field name to message, from the `errors` of a validation problem. */
export type FieldErrors = Record<string, string>;

export function fieldErrors(problem: Problem | null | undefined): FieldErrors {
  const out: FieldErrors = {};
  for (const entry of problem?.errors ?? []) {
    if (!(entry.field in out)) out[entry.field] = entry.message;
  }
  return out;
}

/**
 * A dialog with a form: fields, a cancel button and the action. While the action runs the
 * dialog cannot be dismissed, so nothing typed is lost. A failed action keeps the dialog open
 * and says why.
 */
export function FormDialog({
  isOpen,
  onOpenChange,
  title,
  description,
  submitLabel,
  tone = 'primary',
  onSubmit,
  canSubmit = true,
  children,
  size = 'md',
}: FormDialogProps) {
  const t = useT();
  const [pending, setPending] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);

  const changeOpen = (open: boolean) => {
    if (pending) return;
    if (!open) setProblem(null);
    onOpenChange(open);
  };

  const submit = async (event?: FormEvent) => {
    event?.preventDefault();
    if (pending || !canSubmit) return;
    setPending(true);
    setProblem(null);
    try {
      await onSubmit();
      onOpenChange(false);
    } catch (error) {
      setProblem(toApiError(error).problem);
    } finally {
      setPending(false);
    }
  };

  const errors = fieldErrors(problem);
  const formId = `form-${title.replace(/\W+/g, '-').toLowerCase()}`;

  return (
    <Dialog
      isOpen={isOpen}
      onOpenChange={changeOpen}
      title={title}
      description={description}
      size={size}
      isDismissable={!pending}
      isKeyboardDismissDisabled={pending}
      footer={(close) => (
        <>
          <Button onPress={close} isDisabled={pending}>
            {t('common.cancel')}
          </Button>
          <Button
            type="submit"
            form={formId}
            variant={tone === 'danger' ? 'danger' : 'primary'}
            loading={pending}
            isDisabled={!canSubmit}
          >
            {submitLabel}
          </Button>
        </>
      )}
    >
      <form id={formId} className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
        {problem ? (
          <Banner tone="crit" title={t('work.failed')}>
            {problem.detail || problem.title}
          </Banner>
        ) : null}
        {typeof children === 'function' ? children(errors) : children}
      </form>
    </Dialog>
  );
}

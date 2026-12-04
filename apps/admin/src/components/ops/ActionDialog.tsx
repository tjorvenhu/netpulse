'use client';

import { useState, type ReactNode } from 'react';

import { toApiError } from '@netpulse/api-client';
import { ConfirmDialog, Textarea, useToast, type ConfirmTone } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { useOnChange } from './useOnChange';

export interface ReasonField {
  label: string;
  /** Sent empty when the operator leaves it out. */
  required: boolean;
  /** Bounds of the server. The dialog checks them before it sends. */
  min?: number;
  max?: number;
  placeholder?: string;
}

export interface ActionDialogProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  title: string;
  /** What happens, and whether it can be undone. */
  description?: ReactNode;
  confirmLabel: string;
  tone?: ConfirmTone;
  /** Asks for a reason that goes into the audit log and to the request. */
  reason?: ReasonField;
  /** Runs the request. A rejection keeps the dialog open and shows the reason of the server. */
  onConfirm: (reason: string) => Promise<unknown>;
  /** Toast after success. Left out: no toast. */
  successMessage?: string;
}

/**
 * Confirmation for an action of the operations center, with an optional reason. Built on
 * ConfirmDialog: the dialog closes when the request succeeds and stays open with the message
 * of the server when it fails.
 */
export function ActionDialog({
  isOpen,
  onOpenChange,
  title,
  description,
  confirmLabel,
  tone = 'default',
  reason,
  onConfirm,
  successMessage,
}: ActionDialogProps) {
  const t = useT();
  const toast = useToast();
  const [text, setText] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [fieldError, setFieldError] = useState<string | null>(null);

  useOnChange(isOpen, (open) => {
    if (!open) return;
    setText('');
    setError(null);
    setFieldError(null);
  });

  const confirm = async () => {
    setError(null);
    setFieldError(null);
    const value = text.trim();
    if (reason) {
      const min = reason.required ? Math.max(reason.min ?? 1, 1) : 0;
      if (value.length < min) {
        setFieldError(t('ops.kit.reasonTooShort', { min }));
        throw new Error('reason');
      }
      if (reason.max !== undefined && value.length > reason.max) {
        setFieldError(t('ops.kit.reasonTooLong', { max: reason.max }));
        throw new Error('reason');
      }
    }
    try {
      await onConfirm(value);
      if (successMessage) toast.ok(successMessage);
    } catch (cause) {
      const apiError = toApiError(cause);
      const fields = apiError.fieldErrors;
      if (fields.reason || fields.note) setFieldError(fields.reason ?? fields.note ?? null);
      else setError(apiError.problem.detail || t('ops.kit.failed'));
      throw cause;
    }
  };

  return (
    <ConfirmDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={title}
      confirmLabel={confirmLabel}
      tone={tone}
      onConfirm={confirm}
      errorMessage={error ?? undefined}
    >
      {description || reason ? (
        <div className="np-stack">
          {description ? <div>{description}</div> : null}
          {reason ? (
            <Textarea
              label={reason.label}
              value={text}
              onChange={setText}
              rows={3}
              isRequired={reason.required}
              maxLength={reason.max}
              placeholder={reason.placeholder}
              errorMessage={fieldError ?? undefined}
            />
          ) : null}
        </div>
      ) : undefined}
    </ConfirmDialog>
  );
}

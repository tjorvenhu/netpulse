'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { OctagonExclamationPoint } from 'lucide-react';
import { useState, type ReactNode } from 'react';

import { Button } from '../Button/Button';
import { Dialog } from '../Dialog/Dialog';
import styles from './ConfirmDialog.module.css';

export type ConfirmTone = 'default' | 'danger';

export interface ConfirmDialogProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  /** The question, naming the object: "Revoke node fra-03?" */
  title: string;
  /** What happens on confirm, and whether it can be undone. */
  children?: ReactNode;
  /** Same as `children`, for callers that pass plain text. */
  description?: ReactNode;
  /** The verb of the action ("Revoke"), not "OK". */
  confirmLabel: string;
  /** Defaults to "Cancel". */
  cancelLabel?: string;
  /** `danger` for actions that delete or cannot be undone. */
  tone?: ConfirmTone;
  /**
   * Runs the action. With a promise, the confirm button shows loading until it settles. The
   * dialog closes when it resolves and stays open when it rejects.
   */
  onConfirm: () => void | Promise<void>;
  /** Why the last attempt failed. Shown above the buttons. */
  errorMessage?: ReactNode;
}

/**
 * Asks before an action with consequences. Replaces `confirm()`. A click outside does not
 * close it. Escape cancels.
 */
export function ConfirmDialog({
  isOpen,
  onOpenChange,
  title,
  children,
  description,
  confirmLabel,
  cancelLabel,
  tone = 'default',
  onConfirm,
  errorMessage,
}: ConfirmDialogProps) {
  const t = useSharedT();
  const [pending, setPending] = useState(false);
  const body = children ?? description;

  const handleConfirm = async () => {
    setPending(true);
    try {
      await onConfirm();
      onOpenChange(false);
    } catch {
      // The dialog stays open. The caller reports the reason through `errorMessage`.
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
      size="sm"
      role="alertdialog"
      isDismissable={false}
      isKeyboardDismissDisabled={pending}
      hideCloseButton
      footer={
        <>
          <Button
            variant="ghost"
            isDisabled={pending}
            autoFocus={tone === 'danger'}
            onPress={() => onOpenChange(false)}
          >
            {cancelLabel ?? t('common.cancel')}
          </Button>
          <Button
            variant={tone === 'danger' ? 'danger' : 'primary'}
            loading={pending}
            autoFocus={tone !== 'danger'}
            onPress={() => void handleConfirm()}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      {body || errorMessage ? (
        <>
          {body ? <div className={styles.text}>{body}</div> : null}
          {errorMessage ? (
            <p className={styles.error} role="alert">
              <OctagonExclamationPoint aria-hidden="true" />
              <span>{errorMessage}</span>
            </p>
          ) : null}
        </>
      ) : undefined}
    </Dialog>
  );
}

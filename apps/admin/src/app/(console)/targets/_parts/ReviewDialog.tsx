'use client';

import { useState } from 'react';

import type { AdminTarget } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Select, Textarea } from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import { APPROVAL_BASES, isApprovalBasis, type ReviewAction } from './labels';
import { useOnChange } from '@/components/ops/useOnChange';

const DONE = {
  reject: 'opsTargets.review.rejected',
  disable: 'opsTargets.review.disabled',
  opt_out: 'opsTargets.review.opt_outDone',
} as const;

export interface ReviewRequest {
  target: AdminTarget;
  action: ReviewAction;
}

export interface ReviewDialogProps {
  request: ReviewRequest | null;
  onClose: () => void;
  /** Receives the target as the server returns it after the decision. */
  onDone: (target: AdminTarget) => void;
}

/**
 * The decision on a target: approve with a basis, or reject, disable and record an opt-out with
 * a note. One dialog for the detail page and the review queue.
 */
export function ReviewDialog({ request, onClose, onDone }: ReviewDialogProps) {
  const t = useT();
  const api = useApiClient();
  // The last request stays shown while the dialog closes.
  const [shown, setShown] = useState<ReviewRequest | null>(request);
  const [basis, setBasis] = useState<string>('');
  const [note, setNote] = useState('');
  const [errors, setErrors] = useState<FieldErrors>({});

  useOnChange(request, (next) => {
    if (!next) return;
    setShown(next);
    setBasis(isApprovalBasis(next.target.approval_basis) ? next.target.approval_basis : '');
    setNote('');
    setErrors({});
  });

  if (!shown) return null;
  const { target, action } = shown;
  const name = target.name;

  if (action === 'approve') {
    return (
      <FormDialog
        isOpen={request !== null}
        onOpenChange={(open) => {
          if (!open) onClose();
        }}
        title={t('opsTargets.review.approveTitle', { name })}
        description={
          target.is_anchor
            ? `${t('opsTargets.review.approveText')} ${t('opsTargets.review.approveAnchorText')}`
            : t('opsTargets.review.approveText')
        }
        submitLabel={t('opsTargets.review.approve')}
        size="sm"
        successMessage={t('opsTargets.review.approved', { name })}
        onFieldErrors={setErrors}
        onSubmit={async () => {
          if (basis === '')
            throw new FormCheck({ approval_basis: t('opsTargets.review.basisRequired') });
          const envelope = await api.admin.targets.review(target.id, {
            action: 'approve',
            note: note.trim(),
            approval_basis: basis,
          });
          onDone(envelope.data);
        }}
      >
        <div className={styles.form}>
          <Select
            label={t('opsTargets.form.basis')}
            items={APPROVAL_BASES.map((id) => ({ id, label: t(`opsTargets.basis.${id}`) }))}
            selectedKey={basis === '' ? null : basis}
            onSelectionChange={(key) => setBasis(key)}
            placeholder={t('opsTargets.basis.none')}
            isRequired
            errorMessage={errors.approval_basis}
            fullWidth
          />
          <Textarea
            label={t('opsTargets.review.noteOptional')}
            value={note}
            onChange={setNote}
            rows={3}
            maxLength={500}
            errorMessage={errors.note}
          />
        </div>
      </FormDialog>
    );
  }

  const done = DONE[action];
  return (
    <ActionDialog
      isOpen={request !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t(`opsTargets.review.${action}Title`, { name })}
      description={t(`opsTargets.review.${action}Text`)}
      confirmLabel={t(`opsTargets.review.${action}`)}
      tone={action === 'reject' ? 'default' : 'danger'}
      reason={{ label: t('opsTargets.review.note'), required: true, min: 3, max: 500 }}
      successMessage={t(done, { name })}
      onConfirm={async (reason) => {
        const envelope = await api.admin.targets.review(target.id, { action, note: reason });
        onDone(envelope.data);
      }}
    />
  );
}

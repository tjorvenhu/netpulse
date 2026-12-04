'use client';

import { useState } from 'react';

import { toApiError, type AdminTarget } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Select, Textarea, useToast } from '@netpulse/ui';

import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import styles from '@/components/ops/ops.module.css';
import { useOnChange } from '@/components/ops/useOnChange';
import { useT } from '@/i18n/client';

import { APPROVAL_BASES, commonBasis, type ApprovalBasis } from './basis';

export interface BulkApproveDialogProps {
  /** The targets to approve, null while closed. */
  targets: AdminTarget[] | null;
  onClose: () => void;
  /** Called after the run, also when some targets failed, so the list can reload. */
  onDone: () => void;
}

/**
 * Approves several targets with one basis and one note. The server has no bulk route for reviews,
 * so each target gets its own review request and its own audit entry. Targets that fail stay in
 * the queue and are named in the message.
 */
export function BulkApproveDialog({ targets, onClose, onDone }: BulkApproveDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [shown, setShown] = useState<AdminTarget[]>(targets ?? []);
  const [basis, setBasis] = useState('');
  const [note, setNote] = useState('');
  const [errors, setErrors] = useState<FieldErrors>({});

  useOnChange(targets, (next) => {
    if (!next) return;
    setShown(next);
    setBasis(commonBasis(next));
    setNote('');
    setErrors({});
  });

  const count = shown.length;
  const anchors = shown.some((target) => target.is_anchor);

  return (
    <FormDialog
      isOpen={targets !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('opsTargets.review.bulkApproveTitle', { count })}
      description={
        anchors
          ? `${t('opsTargets.review.bulkApproveText')} ${t('opsTargets.review.approveAnchorText')}`
          : t('opsTargets.review.bulkApproveText')
      }
      submitLabel={t('opsTargets.review.bulkApproveSubmit', { count })}
      size="sm"
      onFieldErrors={setErrors}
      onSubmit={async () => {
        if (basis === '')
          throw new FormCheck({ approval_basis: t('opsTargets.review.basisRequired') });
        const failed: string[] = [];
        let firstError = '';
        for (const target of shown) {
          try {
            await api.admin.targets.review(target.id, {
              action: 'approve',
              note: note.trim(),
              approval_basis: basis as ApprovalBasis,
            });
          } catch (cause) {
            failed.push(target.name);
            firstError ||= toApiError(cause).problem.detail ?? '';
          }
        }
        onDone();
        const approved = count - failed.length;
        if (failed.length === 0) {
          toast.ok(t('opsTargets.review.bulkApproved', { count: approved }));
        } else {
          toast.error(
            t('opsTargets.review.bulkPartial', { approved, failed: failed.length }),
            [failed.slice(0, 5).join(', '), firstError].filter((part) => part !== '').join('. '),
          );
        }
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

'use client';

import { useState } from 'react';

import type { MeasurementPlan } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import type { MenuEntry } from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { PlanForm } from './PlanForm';

export type PlanActionKind = 'edit' | 'activate' | 'pause' | 'archive' | 'restore' | 'delete';

/** The actions the server allows for a plan in its state. Delete is left out where it would fail. */
export function planActions(plan: MeasurementPlan): PlanActionKind[] {
  const out: PlanActionKind[] = [];
  if (plan.status !== 'archived') out.push('edit');
  if (plan.status === 'draft' || plan.status === 'paused') out.push('activate');
  if (plan.status === 'active') out.push('pause');
  if (plan.status === 'archived') out.push('restore');
  else out.push('archive');
  if (!plan.built_in && plan.status !== 'active') out.push('delete');
  return out;
}

/**
 * Edit form and confirmations for the actions of a plan, plus the menu entries that open them.
 * `onChanged` gets the new plan, or null after a delete.
 */
export function usePlanActions(onChanged: (plan: MeasurementPlan | null) => void) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('plans.write');
  const [open, setOpen] = useState<{ kind: PlanActionKind; plan: MeasurementPlan } | null>(null);

  const menu = (plan: MeasurementPlan): MenuEntry[] =>
    canWrite
      ? planActions(plan).map((kind) => ({
          id: kind,
          label: t(`opsPlanning.plans.actions.${kind}`),
          ...(kind === 'delete' || kind === 'archive' ? { danger: true } : {}),
        }))
      : [];

  const start = (kind: PlanActionKind, plan: MeasurementPlan) => setOpen({ kind, plan });
  const close = (isOpen: boolean) => {
    if (!isOpen) setOpen(null);
  };

  const run = async (call: () => Promise<MeasurementPlan | null>) => {
    if (!open) return;
    const result = await call();
    onChanged(result);
  };

  const plan = open?.plan;
  const name = plan?.name ?? '';
  const kind = open?.kind;

  const confirms: Record<
    Exclude<PlanActionKind, 'edit'>,
    {
      title: string;
      text: string;
      done: string;
      tone: 'default' | 'danger';
      call: () => Promise<MeasurementPlan | null>;
    }
  > | null = plan
    ? {
        activate: {
          title: t('opsPlanning.plans.confirm.activateTitle', { name }),
          text: t('opsPlanning.plans.confirm.activateText'),
          done: t('opsPlanning.plans.done.activated'),
          tone: 'default',
          call: async () => (await api.admin.plans.activate(plan.id)).data,
        },
        pause: {
          title: t('opsPlanning.plans.confirm.pauseTitle', { name }),
          text: t('opsPlanning.plans.confirm.pauseText'),
          done: t('opsPlanning.plans.done.paused'),
          tone: 'default',
          call: async () => (await api.admin.plans.pause(plan.id)).data,
        },
        archive: {
          title: t('opsPlanning.plans.confirm.archiveTitle', { name }),
          text: t('opsPlanning.plans.confirm.archiveText'),
          done: t('opsPlanning.plans.done.archived'),
          tone: 'danger',
          call: async () => (await api.admin.plans.update(plan.id, { status: 'archived' })).data,
        },
        restore: {
          title: t('opsPlanning.plans.confirm.restoreTitle', { name }),
          text: t('opsPlanning.plans.confirm.restoreText'),
          done: t('opsPlanning.plans.done.restored'),
          tone: 'default',
          call: async () => (await api.admin.plans.update(plan.id, { status: 'draft' })).data,
        },
        delete: {
          title: t('opsPlanning.plans.confirm.deleteTitle', { name }),
          text: t('opsPlanning.plans.confirm.deleteText'),
          done: t('opsPlanning.plans.done.deleted'),
          tone: 'danger',
          call: async () => {
            await api.admin.plans.remove(plan.id);
            return null;
          },
        },
      }
    : null;

  const confirm = kind && kind !== 'edit' && confirms ? confirms[kind] : null;

  const dialogs = canWrite ? (
    <>
      <PlanForm
        isOpen={kind === 'edit'}
        onOpenChange={close}
        plan={kind === 'edit' ? (plan ?? null) : null}
        onSaved={(saved) => onChanged(saved)}
      />
      <ActionDialog
        isOpen={confirm !== null}
        onOpenChange={close}
        title={confirm?.title ?? ''}
        description={confirm?.text}
        confirmLabel={kind && kind !== 'edit' ? t(`opsPlanning.plans.actions.${kind}`) : ''}
        tone={confirm?.tone ?? 'default'}
        successMessage={confirm?.done}
        onConfirm={() => run(confirm ? confirm.call : async () => null)}
      />
    </>
  ) : null;

  return { canWrite, menu, start, dialogs };
}

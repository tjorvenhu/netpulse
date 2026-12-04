'use client';

import { useState } from 'react';

import type { Campaign } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import type { MenuEntry } from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { CampaignForm } from './CampaignForm';

export type CampaignActionKind = 'edit' | 'pause' | 'resume' | 'cancel' | 'delete';

const FINAL = ['completed', 'cancelled', 'expired'];

/** The actions the server allows for a campaign in its state. */
export function campaignActions(campaign: Campaign): CampaignActionKind[] {
  const out: CampaignActionKind[] = [];
  const open = !FINAL.includes(campaign.status);
  if (open) out.push('edit');
  if (campaign.status === 'scheduled' || campaign.status === 'running') out.push('pause');
  if (campaign.status === 'paused') out.push('resume');
  if (open) out.push('cancel');
  if (campaign.status !== 'running') out.push('delete');
  return out;
}

/** Edit form and confirmations of a campaign. `onChanged` gets the new campaign, or null after a delete. */
export function useCampaignActions(onChanged: (campaign: Campaign | null) => void) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('campaigns.write');
  const [open, setOpen] = useState<{ kind: CampaignActionKind; campaign: Campaign } | null>(null);

  const menu = (campaign: Campaign): MenuEntry[] =>
    canWrite
      ? campaignActions(campaign).map((kind) => ({
          id: kind,
          label: t(`opsPlanning.campaigns.actions.${kind}`),
          ...(kind === 'delete' || kind === 'cancel' ? { danger: true } : {}),
        }))
      : [];

  const start = (kind: CampaignActionKind, campaign: Campaign) => setOpen({ kind, campaign });
  const close = (isOpen: boolean) => {
    if (!isOpen) setOpen(null);
  };

  const campaign = open?.campaign;
  const kind = open?.kind;
  const name = campaign?.name ?? '';

  const confirm =
    campaign && kind && kind !== 'edit'
      ? {
          pause: {
            title: t('opsPlanning.campaigns.confirm.pauseTitle', { name }),
            text: t('opsPlanning.campaigns.confirm.pauseText'),
            done: t('opsPlanning.campaigns.done.paused'),
            danger: false,
            call: async () =>
              (await api.admin.campaigns.update(campaign.id, { status: 'paused' })).data,
          },
          resume: {
            title: t('opsPlanning.campaigns.confirm.resumeTitle', { name }),
            text: t('opsPlanning.campaigns.confirm.resumeText'),
            done: t('opsPlanning.campaigns.done.resumed'),
            danger: false,
            call: async () =>
              (await api.admin.campaigns.update(campaign.id, { status: 'scheduled' })).data,
          },
          cancel: {
            title: t('opsPlanning.campaigns.confirm.cancelTitle', { name }),
            text: t('opsPlanning.campaigns.confirm.cancelText'),
            done: t('opsPlanning.campaigns.done.cancelled'),
            danger: true,
            call: async () =>
              (await api.admin.campaigns.update(campaign.id, { status: 'cancelled' })).data,
          },
          delete: {
            title: t('opsPlanning.campaigns.confirm.deleteTitle', { name }),
            text: t('opsPlanning.campaigns.confirm.deleteText'),
            done: t('opsPlanning.campaigns.done.deleted'),
            danger: true,
            call: async (): Promise<Campaign | null> => {
              await api.admin.campaigns.remove(campaign.id);
              return null;
            },
          },
        }[kind]
      : null;

  const dialogs = canWrite ? (
    <>
      <CampaignForm
        isOpen={kind === 'edit'}
        onOpenChange={close}
        campaign={kind === 'edit' ? (campaign ?? null) : null}
        onSaved={onChanged}
      />
      <ActionDialog
        isOpen={confirm !== null}
        onOpenChange={close}
        title={confirm?.title ?? ''}
        description={confirm?.text}
        confirmLabel={kind && kind !== 'edit' ? t(`opsPlanning.campaigns.actions.${kind}`) : ''}
        tone={confirm?.danger ? 'danger' : 'default'}
        successMessage={confirm?.done}
        onConfirm={async () => {
          if (!confirm) return;
          onChanged(await confirm.call());
        }}
      />
    </>
  ) : null;

  return { canWrite, menu, start, dialogs };
}

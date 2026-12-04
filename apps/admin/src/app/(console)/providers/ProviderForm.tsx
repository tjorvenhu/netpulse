'use client';

import { useState } from 'react';

import type { Provider, ProviderInput } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Input, Select } from '@netpulse/ui';

import { FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import { useOnChange } from '@/components/ops/useOnChange';

export const PROVIDER_KINDS = [
  'isp',
  'cloud',
  'cdn',
  'dns',
  'hosting',
  'transit',
  'ixp_operator',
  'content',
  'research',
  'other',
] as const;
export const STATUS_API_KINDS = [
  'statuspage_io',
  'incident_io',
  'instatus',
  'betterstack',
  'status_io',
  'google_cloud',
  'aws_health_rss',
  'azure_rss',
  'rss',
  'atom',
  'cachet',
  'cachet_v3',
  'custom',
] as const;

export type ProviderKind = (typeof PROVIDER_KINDS)[number];

export function isProviderKind(value: string): value is ProviderKind {
  return (PROVIDER_KINDS as readonly string[]).includes(value);
}

/** Select key of "no status API": an empty key does not work as a list key. */
const NONE = 'none';

interface FormState {
  name: string;
  slug: string;
  kind: string;
  country: string;
  website: string;
  statusPage: string;
  statusApi: string;
  statusApiKind: string;
}

function fromProvider(provider: Provider | null | undefined): FormState {
  return {
    name: provider?.name ?? '',
    slug: provider?.slug ?? '',
    kind: provider?.kind ?? 'other',
    country: provider?.country ?? '',
    website: provider?.website ?? '',
    statusPage: provider?.status_page_url ?? '',
    statusApi: provider?.status_api_url ?? '',
    statusApiKind: provider?.status_api_kind ?? '',
  };
}

function toInput(form: FormState): ProviderInput {
  return {
    name: form.name.trim(),
    slug: form.slug.trim(),
    kind: form.kind,
    country: form.country.trim() === '' ? null : form.country.trim().toUpperCase(),
    website: form.website.trim(),
    status_page_url: form.statusPage.trim(),
    status_api_url: form.statusApi.trim(),
    status_api_kind: form.statusApiKind,
  };
}

export interface ProviderFormDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  /** Without a provider the dialog creates one. */
  provider?: Provider | null;
  onSaved: (provider: Provider) => void;
}

export function ProviderFormDialog({
  isOpen,
  onOpenChange,
  provider,
  onSaved,
}: ProviderFormDialogProps) {
  const t = useT();
  const api = useApiClient();
  const [form, setForm] = useState<FormState>(fromProvider(provider));
  const [errors, setErrors] = useState<FieldErrors>({});

  useOnChange(isOpen, (open) => {
    if (!open) return;
    setForm(fromProvider(provider));
    setErrors({});
  });

  const set =
    <K extends keyof FormState>(key: K) =>
    (value: FormState[K]) =>
      setForm((previous) => ({ ...previous, [key]: value }));

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={
        provider
          ? t('opsTargets.providers.editTitle', { name: provider.name })
          : t('opsTargets.providers.addTitle')
      }
      submitLabel={provider ? t('common.save') : t('opsTargets.providers.addSubmit')}
      onFieldErrors={setErrors}
      successMessage={
        provider
          ? t('opsTargets.providers.saved')
          : t('opsTargets.providers.created', { name: form.name.trim() })
      }
      onSubmit={async () => {
        const input = toInput(form);
        if (!provider) {
          onSaved((await api.admin.providers.create(input)).data);
          return;
        }
        const before = toInput(fromProvider(provider));
        const body: Partial<ProviderInput> = {};
        for (const key of Object.keys(input) as (keyof ProviderInput)[]) {
          if (input[key] !== before[key]) Object.assign(body, { [key]: input[key] });
        }
        onSaved(
          Object.keys(body).length === 0
            ? provider
            : (await api.admin.providers.update(provider.id, body)).data,
        );
      }}
    >
      <div className={styles.grid}>
        <Input
          label={t('opsTargets.providers.name')}
          value={form.name}
          onChange={set('name')}
          isRequired
          maxLength={120}
          errorMessage={errors.name}
        />
        <Input
          label={t('opsTargets.providers.slug')}
          value={form.slug}
          onChange={set('slug')}
          mono
          description={t('opsTargets.providers.slugHint')}
          errorMessage={errors.slug}
        />
        <Select
          label={t('opsTargets.providers.kindLabel')}
          items={PROVIDER_KINDS.map((id) => ({ id, label: t(`opsTargets.providers.kind.${id}`) }))}
          selectedKey={form.kind}
          onSelectionChange={set('kind')}
          errorMessage={errors.kind}
          fullWidth
        />
        <Input
          label={t('opsTargets.providers.country')}
          value={form.country}
          onChange={set('country')}
          maxLength={2}
          mono
          description={t('opsTargets.providers.countryHint')}
          errorMessage={errors.country}
        />
        <Input
          className={styles.full}
          label={t('opsTargets.providers.website')}
          value={form.website}
          onChange={set('website')}
          type="url"
          mono
          errorMessage={errors.website}
        />
        <Input
          className={styles.full}
          label={t('opsTargets.providers.statusPage')}
          value={form.statusPage}
          onChange={set('statusPage')}
          type="url"
          mono
          errorMessage={errors.status_page_url}
        />
        <Input
          label={t('opsTargets.providers.statusApi')}
          value={form.statusApi}
          onChange={set('statusApi')}
          type="url"
          mono
          description={t('opsTargets.providers.statusApiHint')}
          errorMessage={errors.status_api_url}
        />
        <Select
          label={t('opsTargets.providers.statusApiKind')}
          items={[
            { id: NONE, label: t('opsTargets.providers.noStatusApi') },
            ...STATUS_API_KINDS.map((id) => ({
              id,
              label: t(`opsTargets.providers.apiKind.${id}`),
            })),
          ]}
          selectedKey={form.statusApiKind === '' ? NONE : form.statusApiKind}
          onSelectionChange={(key) => set('statusApiKind')(key === NONE ? '' : key)}
          errorMessage={errors.status_api_kind}
          fullWidth
        />
      </div>
    </FormDialog>
  );
}

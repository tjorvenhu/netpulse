'use client';

import { useMemo, useState } from 'react';

import type { AdminTarget, MeasurementType, TargetInput } from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import { Checkbox, Input, Select, Switch, Textarea } from '@netpulse/ui';

import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { numberOrNull, splitList } from '@/components/ops/form';
import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import {
  ALLOWED_PORTS,
  APPROVAL_BASES,
  isApprovalBasis,
  MEASUREMENT_TYPES,
  TARGET_CATEGORIES,
  TARGET_SCOPES,
} from './labels';
import local from './targets.module.css';
import { useOnChange } from '@/components/ops/useOnChange';

/** Select key of "no provider" and "no basis": an empty key does not work as a list key. */
const NONE = 'none';

interface FormState {
  name: string;
  slug: string;
  host: string;
  category: string;
  scope: string;
  ipVersion: '0' | '4' | '6';
  protocols: MeasurementType[];
  ports: string;
  providerId: string;
  asn: string;
  country: string;
  city: string;
  latitude: string;
  longitude: string;
  priority: string;
  maxRequests: string;
  maxNodes: string;
  minNodes: string;
  basis: string;
  basisNote: string;
  sourceUrl: string;
  tags: string;
  anycast: boolean;
  anchor: boolean;
  enabled: boolean;
}

const EMPTY: FormState = {
  name: '',
  slug: '',
  host: '',
  category: 'service',
  scope: 'regional',
  ipVersion: '0',
  protocols: ['ping'],
  ports: '',
  providerId: '',
  asn: '',
  country: '',
  city: '',
  latitude: '',
  longitude: '',
  priority: '50',
  maxRequests: '60',
  maxNodes: '50',
  minNodes: '3',
  basis: '',
  basisNote: '',
  sourceUrl: '',
  tags: '',
  anycast: false,
  anchor: false,
  enabled: true,
};

function fromTarget(target: AdminTarget): FormState {
  const text = (value: number | null) => (value === null ? '' : String(value));
  return {
    name: target.name,
    slug: target.slug,
    host: target.host,
    category: target.category,
    scope: target.scope,
    ipVersion: String(target.ip_version) as FormState['ipVersion'],
    protocols: [...target.protocols],
    ports: target.ports.join(', '),
    providerId: target.provider?.id ?? '',
    asn: text(target.asn),
    country: target.country ?? '',
    city: target.city,
    latitude: text(target.latitude),
    longitude: text(target.longitude),
    priority: String(target.priority),
    maxRequests: String(target.max_requests_per_min),
    maxNodes: String(target.max_nodes),
    minNodes: String(target.min_nodes),
    basis: target.approval_basis,
    basisNote: target.approval_note,
    sourceUrl: target.source_url,
    tags: target.tags.join(', '),
    anycast: target.anycast,
    anchor: target.is_anchor,
    enabled: target.enabled,
  };
}

/** The body of the request. Numbers that are not numbers become field errors. */
function toInput(form: FormState, notANumber: string): TargetInput {
  const errors: FieldErrors = {};
  const whole = (field: string, text: string): number => {
    const value = numberOrNull(text);
    if (value === null || !Number.isInteger(value)) {
      errors[field] = notANumber;
      return 0;
    }
    return value;
  };
  const optional = (field: string, text: string, integer: boolean): number | null => {
    if (text.trim() === '') return null;
    const value = numberOrNull(text.replace(/^as/i, ''));
    if (value === null || (integer && !Number.isInteger(value))) {
      errors[field] = notANumber;
      return null;
    }
    return value;
  };
  const ports: number[] = [];
  for (const part of splitList(form.ports)) {
    const value = Number(part);
    if (!Number.isInteger(value)) errors.ports = notANumber;
    else ports.push(value);
  }
  const input: TargetInput = {
    name: form.name.trim(),
    slug: form.slug.trim(),
    host: form.host.trim(),
    category: form.category,
    scope: form.scope,
    ip_version: Number(form.ipVersion),
    protocols: form.protocols,
    ports,
    provider_id: form.providerId === '' ? null : form.providerId,
    asn: optional('asn', form.asn, true),
    country: form.country.trim() === '' ? null : form.country.trim().toUpperCase(),
    city: form.city.trim(),
    latitude: optional('latitude', form.latitude, false),
    longitude: optional('longitude', form.longitude, false),
    priority: whole('priority', form.priority),
    max_requests_per_min: whole('max_requests_per_min', form.maxRequests),
    max_nodes: whole('max_nodes', form.maxNodes),
    min_nodes: whole('min_nodes', form.minNodes),
    approval_basis: form.basis,
    approval_note: form.basisNote.trim(),
    source_url: form.sourceUrl.trim(),
    tags: splitList(form.tags),
    anycast: form.anycast,
    is_anchor: form.anchor,
    enabled: form.enabled,
  };
  if (Object.keys(errors).length > 0) throw new FormCheck(errors);
  return input;
}

/** Only the fields that differ from the stored target: a PATCH changes what it names. */
function changedFields(input: TargetInput, before: TargetInput): Partial<TargetInput> {
  const out: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(input)) {
    if (JSON.stringify(value) !== JSON.stringify(before[key as keyof TargetInput]))
      out[key] = value;
  }
  return out as Partial<TargetInput>;
}

export interface TargetFormDialogProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  /** Without a target the dialog creates one. */
  target?: AdminTarget | null;
  onSaved: (target: AdminTarget) => void;
}

export function TargetFormDialog({ isOpen, onOpenChange, target, onSaved }: TargetFormDialogProps) {
  const t = useT();
  const api = useApiClient();
  const [form, setForm] = useState<FormState>(EMPTY);
  const [errors, setErrors] = useState<FieldErrors>({});

  useOnChange(isOpen, (open) => {
    if (!open) return;
    setForm(target ? fromTarget(target) : EMPTY);
    setErrors({});
  });

  const providers = useQuery(isOpen ? 'admin/providers?limit=200' : null, (client, signal) =>
    client.admin.providers.list({ limit: 200 }, { signal }),
  );

  const set =
    <K extends keyof FormState>(key: K) =>
    (value: FormState[K]) =>
      setForm((previous) => ({ ...previous, [key]: value }));

  const providerItems = useMemo(
    () => [
      { id: NONE, label: t('opsTargets.form.noProvider') },
      ...(providers.data ?? []).map((provider) => ({ id: provider.id, label: provider.name })),
      // A provider beyond the first 200 stays selectable.
      ...(target?.provider &&
      !(providers.data ?? []).some((provider) => provider.id === target.provider?.id)
        ? [{ id: target.provider.id, label: target.provider.name }]
        : []),
    ],
    [providers.data, target, t],
  );

  const allowedPorts = useMemo(() => {
    const ports = new Set<number>();
    for (const type of form.protocols)
      for (const port of ALLOWED_PORTS[type] ?? []) ports.add(port);
    return [...ports].sort((a, b) => a - b);
  }, [form.protocols]);

  const basisItems = useMemo(
    () => [
      { id: NONE, label: t('opsTargets.basis.none') },
      ...APPROVAL_BASES.map((id) => ({ id, label: t(`opsTargets.basis.${id}`) })),
      ...(form.basis !== '' && !isApprovalBasis(form.basis)
        ? [{ id: form.basis, label: form.basis }]
        : []),
    ],
    [form.basis, t],
  );

  const toggleProtocol = (type: MeasurementType, on: boolean) =>
    setForm((previous) => ({
      ...previous,
      protocols: on
        ? [...previous.protocols, type]
        : previous.protocols.filter((entry) => entry !== type),
    }));

  const submit = async () => {
    if (form.protocols.length === 0)
      throw new FormCheck({ protocols: t('opsTargets.form.pickProtocol') });
    const input = toInput(form, t('opsTargets.form.notANumber'));
    if (!target) {
      const envelope = await api.admin.targets.create(input);
      onSaved(envelope.data);
      return;
    }
    const body = changedFields(input, toInput(fromTarget(target), ''));
    if (Object.keys(body).length === 0) {
      onSaved(target);
      return;
    }
    const envelope = await api.admin.targets.update(target.id, body);
    onSaved(envelope.data);
  };

  const anchorPorts = form.anchor;
  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={
        target
          ? t('opsTargets.form.editTitle', { name: target.name })
          : t('opsTargets.form.createTitle')
      }
      description={
        target
          ? target.status === 'approved'
            ? t('opsTargets.form.editHostWarning')
            : undefined
          : t('opsTargets.form.createText')
      }
      submitLabel={target ? t('opsTargets.form.save') : t('opsTargets.form.create')}
      size="lg"
      onSubmit={submit}
      onFieldErrors={setErrors}
      successMessage={
        target
          ? t('opsTargets.form.saved')
          : t('opsTargets.form.created', { name: form.name.trim() })
      }
    >
      <fieldset className={local.fieldset}>
        <legend className={local.legend}>{t('opsTargets.form.sectionTarget')}</legend>
        <div className={styles.grid}>
          <Input
            label={t('opsTargets.form.name')}
            value={form.name}
            onChange={set('name')}
            isRequired
            maxLength={120}
            errorMessage={errors.name}
          />
          <Input
            label={t('opsTargets.form.slug')}
            value={form.slug}
            onChange={set('slug')}
            mono
            description={t('opsTargets.form.slugHint')}
            errorMessage={errors.slug}
          />
          <Input
            className={styles.full}
            label={t('opsTargets.form.host')}
            value={form.host}
            onChange={set('host')}
            mono
            isRequired
            description={t('opsTargets.form.hostHint')}
            errorMessage={errors.host}
          />
          <Select
            label={t('opsTargets.form.category')}
            items={TARGET_CATEGORIES.map((id) => ({ id, label: t(`state.targetCategory.${id}`) }))}
            selectedKey={form.category}
            onSelectionChange={set('category')}
            description={form.category === 'throughput' ? t('opsTargets.form.throughputHint') : undefined}
            errorMessage={errors.category}
            fullWidth
          />
          <Select
            label={t('opsTargets.form.provider')}
            items={providerItems}
            selectedKey={form.providerId === '' ? NONE : form.providerId}
            onSelectionChange={(key) => set('providerId')(key === NONE ? '' : key)}
            errorMessage={errors.provider_id}
            fullWidth
          />
          <Input
            label={t('opsTargets.form.sourceUrl')}
            value={form.sourceUrl}
            onChange={set('sourceUrl')}
            type="url"
            mono
            errorMessage={errors.source_url}
          />
          <Input
            label={t('opsTargets.form.tags')}
            value={form.tags}
            onChange={set('tags')}
            description={t('opsTargets.form.tagsHint')}
            errorMessage={errors.tags}
          />
        </div>
      </fieldset>

      <fieldset className={local.fieldset}>
        <legend className={local.legend}>{t('opsTargets.form.sectionMeasurement')}</legend>
        <div className={local.checks} role="group" aria-label={t('opsTargets.form.protocols')}>
          {MEASUREMENT_TYPES.map((type) => (
            <Checkbox
              key={type}
              isSelected={form.protocols.includes(type)}
              onChange={(on) => toggleProtocol(type, on)}
              isInvalid={errors.protocols !== undefined}
            >
              {t(`opsTargets.type.${type}`)}
            </Checkbox>
          ))}
        </div>
        {errors.protocols ? (
          <p className={local.fieldError} role="alert">
            {errors.protocols}
          </p>
        ) : null}
        <div className={styles.grid}>
          <Input
            label={t('opsTargets.form.ports')}
            value={form.ports}
            onChange={set('ports')}
            mono
            description={
              anchorPorts
                ? t('opsTargets.form.portsAnchorHint')
                : t('opsTargets.form.portsHint', {
                    ports: allowedPorts.length > 0 ? allowedPorts.join(', ') : t('common.none'),
                  })
            }
            errorMessage={errors.ports}
          />
          <Select
            label={t('opsTargets.form.ipVersion')}
            items={[
              { id: '0', label: t('opsTargets.ipVersion.any') },
              { id: '4', label: t('opsTargets.ipVersion.v4') },
              { id: '6', label: t('opsTargets.ipVersion.v6') },
            ]}
            selectedKey={form.ipVersion}
            onSelectionChange={(key) => set('ipVersion')(key as FormState['ipVersion'])}
            errorMessage={errors.ip_version}
            fullWidth
          />
          <Select
            label={t('opsTargets.form.scope')}
            items={TARGET_SCOPES.map((id) => ({ id, label: t(`opsTargets.scope.${id}`) }))}
            selectedKey={form.scope}
            onSelectionChange={set('scope')}
            errorMessage={errors.scope}
            fullWidth
          />
          <Input
            label={t('opsTargets.form.priority')}
            value={form.priority}
            onChange={set('priority')}
            inputMode="numeric"
            description={t('opsTargets.form.priorityHint')}
            errorMessage={errors.priority}
          />
        </div>
        <div className={local.switches}>
          <Switch isSelected={form.anycast} onChange={set('anycast')}>
            {t('opsTargets.form.anycast')}
          </Switch>
          <Switch
            isSelected={form.anchor}
            onChange={set('anchor')}
            description={t('opsTargets.form.anchorHint')}
          >
            {t('opsTargets.form.anchor')}
          </Switch>
          <Switch isSelected={form.enabled} onChange={set('enabled')}>
            {t('opsTargets.form.enabled')}
          </Switch>
        </div>
        {errors.is_anchor ? (
          <p className={local.fieldError} role="alert">
            {errors.is_anchor}
          </p>
        ) : null}
      </fieldset>

      <fieldset className={local.fieldset}>
        <legend className={local.legend}>{t('opsTargets.form.sectionLimits')}</legend>
        <div className={styles.grid}>
          <Input
            label={t('opsTargets.form.maxRequests')}
            value={form.maxRequests}
            onChange={set('maxRequests')}
            inputMode="numeric"
            errorMessage={errors.max_requests_per_min}
          />
          <Input
            label={t('opsTargets.form.maxNodes')}
            value={form.maxNodes}
            onChange={set('maxNodes')}
            inputMode="numeric"
            errorMessage={errors.max_nodes}
          />
          <Input
            label={t('opsTargets.form.minNodes')}
            value={form.minNodes}
            onChange={set('minNodes')}
            inputMode="numeric"
            errorMessage={errors.min_nodes}
          />
        </div>
      </fieldset>

      <fieldset className={local.fieldset}>
        <legend className={local.legend}>{t('opsTargets.form.sectionPlace')}</legend>
        <div className={styles.grid}>
          <Input
            label={t('opsTargets.form.asn')}
            value={form.asn}
            onChange={set('asn')}
            inputMode="numeric"
            mono
            errorMessage={errors.asn}
          />
          <Input
            label={t('opsTargets.form.country')}
            value={form.country}
            onChange={set('country')}
            maxLength={2}
            mono
            description={t('opsTargets.form.countryHint')}
            errorMessage={errors.country}
          />
          <Input
            label={t('opsTargets.form.city')}
            value={form.city}
            onChange={set('city')}
            maxLength={100}
            errorMessage={errors.city}
          />
          <div className={local.pair}>
            <Input
              label={t('opsTargets.form.latitude')}
              value={form.latitude}
              onChange={set('latitude')}
              inputMode="decimal"
              errorMessage={errors.latitude}
            />
            <Input
              label={t('opsTargets.form.longitude')}
              value={form.longitude}
              onChange={set('longitude')}
              inputMode="decimal"
              errorMessage={errors.longitude}
            />
          </div>
        </div>
      </fieldset>

      <fieldset className={local.fieldset}>
        <legend className={local.legend}>{t('opsTargets.form.sectionApproval')}</legend>
        <div className={styles.grid}>
          <Select
            label={t('opsTargets.form.basis')}
            items={basisItems}
            selectedKey={form.basis === '' ? NONE : form.basis}
            onSelectionChange={(key) => set('basis')(key === NONE ? '' : key)}
            errorMessage={errors.approval_basis}
            fullWidth
          />
          <Textarea
            label={t('opsTargets.form.basisNote')}
            value={form.basisNote}
            onChange={set('basisNote')}
            rows={2}
            maxLength={500}
            errorMessage={errors.approval_note}
          />
        </div>
      </fieldset>
    </FormDialog>
  );
}

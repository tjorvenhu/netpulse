'use client';

import { Ellipsis, Pause, Play, ShieldCheck } from 'lucide-react';
import { useState } from 'react';

import type { AdminNodeDetail, MeasurementType, NodeAction } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Button, Combobox, Input, Menu, Select, useToast, type MenuEntry, type SelectItem } from '@netpulse/ui';

import { useEraseMeasurements } from '@/components/accounts/useEraseMeasurements';
import { ActionDialog } from '@/components/ops/ActionDialog';
import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { numberOrNull, splitList } from '@/components/ops/form';
import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

type ConfirmKind =
  | 'pause'
  | 'resume'
  | 'maintenanceOn'
  | 'maintenanceOff'
  | 'quarantine'
  | 'release'
  | 'approve'
  | 'refreshPlan'
  | 'makeAnchor'
  | 'makeProbe'
  | 'revoke'
  | 'retire';

type FormKind = 'rename' | 'setTags' | 'setLocation' | 'diagnostic';

const ALL_TYPES: MeasurementType[] = ['ping', 'dns', 'http', 'tcp', 'tls', 'traceroute', 'ntp', 'quic', 'throughput'];

const REASON: Partial<Record<ConfirmKind, 'required' | 'optional'>> = {
  quarantine: 'required',
  revoke: 'required',
  pause: 'optional',
};

const DANGER = new Set<ConfirmKind>(['quarantine', 'revoke', 'retire']);

function confirmBody(kind: ConfirmKind, reason: string): NodeAction {
  switch (kind) {
    case 'pause':
      return { action: 'pause', reason };
    case 'resume':
      return { action: 'resume' };
    case 'maintenanceOn':
      return { action: 'maintenance', enabled: true };
    case 'maintenanceOff':
      return { action: 'maintenance', enabled: false };
    case 'quarantine':
      return { action: 'quarantine', reason };
    case 'release':
      return { action: 'release_quarantine' };
    case 'approve':
      return { action: 'approve' };
    case 'refreshPlan':
      return { action: 'refresh_plan' };
    case 'makeAnchor':
      return { action: 'set_role', role: 'anchor' };
    case 'makeProbe':
      return { action: 'set_role', role: 'probe' };
    case 'revoke':
      return { action: 'revoke', reason };
    case 'retire':
      return { action: 'retire' };
  }
}

const ENDED = new Set(['revoked', 'retired']);

/** Which actions the node can take now, following the rules of POST /nodes/{id}/actions. */
function available(node: AdminNodeDetail): Set<ConfirmKind | FormKind> {
  const out = new Set<ConfirmKind | FormKind>(['rename', 'setTags', 'setLocation']);
  const ended = ENDED.has(node.status);
  if (node.status === 'pending') out.add('approve');
  if (node.paused) out.add('resume');
  else if (!ended) out.add('pause');
  if (['online', 'degraded', 'offline', 'updating'].includes(node.status)) out.add('maintenanceOn');
  if (node.status === 'maintenance') out.add('maintenanceOff');
  if (node.status === 'quarantined') out.add('release');
  else if (!ended) out.add('quarantine');
  if (!ended) out.add('refreshPlan');
  if (node.role === 'anchor') out.add('makeProbe');
  else if (!ended) out.add('makeAnchor');
  if ((node.status === 'online' || node.status === 'degraded') && !node.paused) out.add('diagnostic');
  if (node.status !== 'revoked') out.add('revoke');
  if (node.status !== 'retired') out.add('retire');
  return out;
}

export interface NodeActionsProps {
  node: AdminNodeDetail;
  /** Called after an action changed the node. */
  onChanged: () => void;
}

/** The actions of the node detail: a few buttons for the frequent ones, a menu for the rest. */
export function NodeActions({ node, onChanged }: NodeActionsProps) {
  const t = useT();
  const toast = useToast();
  const api = useApiClient();
  const [confirm, setConfirm] = useState<ConfirmKind | null>(null);
  const [form, setForm] = useState<FormKind | null>(null);
  const [errors, setErrors] = useState<FieldErrors>({});

  const [displayName, setDisplayName] = useState('');
  const [tags, setTags] = useState('');
  const [country, setCountry] = useState('');
  const [city, setCity] = useState('');
  const [latitude, setLatitude] = useState('');
  const [longitude, setLongitude] = useState('');
  const [type, setType] = useState<MeasurementType>('ping');
  const [targetId, setTargetId] = useState<string | null>(null);

  const can = available(node);
  const name = node.display_name || node.name;
  const erase = useEraseMeasurements();

  const label = (kind: ConfirmKind | FormKind): string => t(`opsNodes.actions.${kind}`);

  const openForm = (kind: FormKind) => {
    setErrors({});
    if (kind === 'rename') setDisplayName(node.display_name);
    if (kind === 'setTags') setTags(node.tags.join(', '));
    if (kind === 'setLocation') {
      setCountry(node.country ?? '');
      setCity(node.city);
      setLatitude(node.latitude === null ? '' : String(node.latitude));
      setLongitude(node.longitude === null ? '' : String(node.longitude));
    }
    if (kind === 'diagnostic') {
      setType('ping');
      setTargetId(null);
    }
    setForm(kind);
  };

  const open = (kind: ConfirmKind | FormKind) => {
    if (kind === 'rename' || kind === 'setTags' || kind === 'setLocation' || kind === 'diagnostic') openForm(kind);
    else setConfirm(kind);
  };

  const runConfirm = async (reason: string) => {
    if (!confirm) return;
    await api.admin.nodes.action(node.id, confirmBody(confirm, reason));
    onChanged();
  };

  const submitForm = async () => {
    if (!form) return;
    let body: NodeAction;
    switch (form) {
      case 'rename':
        body = { action: 'rename', display_name: displayName.trim() };
        break;
      case 'setTags':
        body = { action: 'set_tags', tags: splitList(tags) };
        break;
      case 'setLocation': {
        const lat = numberOrNull(latitude);
        const lon = numberOrNull(longitude);
        const code = country.trim().toUpperCase();
        const check: FieldErrors = {};
        if (!/^[A-Z]{2}$/.test(code)) check.country = t('opsNodes.actions.invalidCountry');
        if (lat === null) check.latitude = t('opsNodes.actions.invalidNumber');
        if (lon === null) check.longitude = t('opsNodes.actions.invalidNumber');
        if (Object.keys(check).length > 0 || lat === null || lon === null) throw new FormCheck(check);
        body = { action: 'set_location', country: code, city: city.trim(), latitude: lat, longitude: lon };
        break;
      }
      case 'diagnostic':
        if (!targetId) throw new FormCheck({ target_id: t('opsNodes.actions.targetRequired') });
        body = { action: 'diagnostic', measurement_type: type, target_id: targetId };
        break;
    }
    const result = await api.admin.nodes.action(node.id, body);
    if (form === 'diagnostic') {
      const job = result.data.job_id;
      toast.ok(t('opsNodes.actions.diagnosticQueued'), job ? t('opsNodes.actions.diagnosticJob', { id: job }) : undefined);
    } else {
      toast.ok(t('opsNodes.actions.done', { action: label(form) }));
    }
    onChanged();
  };

  const loadTargets = async (query: string, signal: AbortSignal): Promise<SelectItem[]> => {
    const page = await api.admin.targets.list({ q: query || undefined, limit: 20 }, { signal });
    return page.data.map((target) => ({ id: target.id, label: `${target.name} (${target.host})` }));
  };

  const capabilityTypes = node.capabilities.measurement_types;
  const types = Array.isArray(capabilityTypes)
    ? ALL_TYPES.filter((entry) => (capabilityTypes as unknown[]).includes(entry))
    : ALL_TYPES;

  const menuOrder: (ConfirmKind | FormKind)[] = [
    'maintenanceOn',
    'maintenanceOff',
    'refreshPlan',
    'diagnostic',
    'rename',
    'setTags',
    'setLocation',
    'makeAnchor',
    'makeProbe',
    'release',
    'quarantine',
    'revoke',
    'retire',
  ];
  const entries: MenuEntry[] = [];
  let separated = false;
  for (const kind of menuOrder) {
    if (!can.has(kind)) continue;
    const danger = kind === 'quarantine' || kind === 'revoke' || kind === 'retire';
    if (danger && !separated) {
      entries.push({ type: 'separator', id: 'separator' });
      separated = true;
    }
    entries.push({ id: kind, label: label(kind), danger });
  }
  if (!separated) entries.push({ type: 'separator', id: 'separator' });
  entries.push({
    id: 'eraseMeasurements',
    label: t('dataRights.erase.action'),
    danger: true,
    onAction: () =>
      void erase({
        title: t('dataRights.erase.nodeTitle', { name }),
        description: t('dataRights.erase.nodeText'),
        call: () => api.admin.dataRights.eraseNode(node.id),
      }),
  });

  const reasonMode = confirm ? REASON[confirm] : undefined;

  return (
    <>
      <div className={styles.actions}>
        {can.has('approve') ? (
          <Button variant="primary" iconStart={<ShieldCheck />} onPress={() => open('approve')}>
            {label('approve')}
          </Button>
        ) : null}
        {can.has('resume') ? (
          <Button iconStart={<Play />} onPress={() => open('resume')}>
            {label('resume')}
          </Button>
        ) : null}
        {can.has('pause') ? (
          <Button iconStart={<Pause />} onPress={() => open('pause')}>
            {label('pause')}
          </Button>
        ) : null}
        <Menu
          aria-label={t('opsNodes.actions.menu')}
          trigger={
            <Button iconStart={<Ellipsis />}>{t('opsNodes.actions.menu')}</Button>
          }
          items={entries}
          onAction={(id) => {
            if (id !== 'eraseMeasurements') open(id as ConfirmKind | FormKind);
          }}
        />
      </div>

      <ActionDialog
        isOpen={confirm !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setConfirm(null);
        }}
        title={confirm ? t(`opsNodes.actions.${confirm}Title`, { name }) : ''}
        description={
          confirm === 'makeAnchor' && node.ownership !== 'platform'
            ? `${t('opsNodes.actions.makeAnchorText')} ${t('opsNodes.actions.makeAnchorForeignText')}`
            : confirm
              ? t(`opsNodes.actions.${confirm}Text`)
              : undefined
        }
        confirmLabel={confirm ? label(confirm) : ''}
        tone={confirm && DANGER.has(confirm) ? 'danger' : 'default'}
        reason={
          reasonMode
            ? {
                label: reasonMode === 'required' ? t('ops.kit.reasonRequired') : t('ops.kit.reasonOptional'),
                required: reasonMode === 'required',
                min: reasonMode === 'required' ? 1 : 0,
                max: 200,
              }
            : undefined
        }
        onConfirm={runConfirm}
        successMessage={confirm ? t('opsNodes.actions.done', { action: label(confirm) }) : undefined}
      />

      <FormDialog
        isOpen={form !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setForm(null);
        }}
        title={form ? t(`opsNodes.actions.${form}Title`, { name }) : ''}
        description={
          form === 'setLocation'
            ? t('opsNodes.actions.setLocationText')
            : form === 'diagnostic'
              ? t('opsNodes.actions.diagnosticText')
              : undefined
        }
        submitLabel={form ? label(form) : ''}
        onSubmit={submitForm}
        onFieldErrors={setErrors}
      >
        {form === 'rename' ? (
          <Input
            label={t('opsNodes.actions.displayName')}
            description={t('opsNodes.actions.displayNameHint')}
            value={displayName}
            onChange={setDisplayName}
            maxLength={80}
            autoFocus
            errorMessage={errors.display_name}
          />
        ) : null}
        {form === 'setTags' ? (
          <Input
            label={t('opsNodes.actions.tags')}
            description={t('opsNodes.actions.tagsHint')}
            value={tags}
            onChange={setTags}
            mono
            autoFocus
            errorMessage={errors.tags}
          />
        ) : null}
        {form === 'setLocation' ? (
          <div className={styles.grid}>
            <Input
              label={t('opsNodes.actions.country')}
              description={t('opsNodes.actions.countryHint')}
              value={country}
              onChange={setCountry}
              maxLength={2}
              mono
              isRequired
              errorMessage={errors.country}
            />
            <Input label={t('opsNodes.actions.city')} value={city} onChange={setCity} maxLength={100} errorMessage={errors.city} />
            <Input
              label={t('opsNodes.actions.latitude')}
              value={latitude}
              onChange={setLatitude}
              inputMode="decimal"
              mono
              isRequired
              errorMessage={errors.latitude}
            />
            <Input
              label={t('opsNodes.actions.longitude')}
              value={longitude}
              onChange={setLongitude}
              inputMode="decimal"
              mono
              isRequired
              errorMessage={errors.longitude}
            />
          </div>
        ) : null}
        {form === 'diagnostic' ? (
          <>
            <Select<MeasurementType>
              label={t('opsNodes.actions.measurementType')}
              items={types.map((entry) => ({ id: entry, label: entry }))}
              selectedKey={type}
              onSelectionChange={setType}
              errorMessage={errors.measurement_type}
              fullWidth
            />
            <Combobox
              label={t('opsNodes.actions.target')}
              placeholder={t('opsNodes.actions.targetSearch')}
              loadItems={loadTargets}
              selectedKey={targetId}
              onSelectionChange={setTargetId}
              errorMessage={errors.target_id}
              isRequired
              fullWidth
            />
          </>
        ) : null}
      </FormDialog>
    </>
  );
}

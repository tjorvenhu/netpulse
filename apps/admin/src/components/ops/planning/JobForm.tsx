'use client';

import { useState } from 'react';

import type { Job, JobCreate } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Input, SegmentedControl, Select } from '@netpulse/ui';

import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { numberOrNull } from '@/components/ops/form';
import opsStyles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import { isMeasurementType, LIMITS, MEASUREMENT_TYPES } from './constants';
import { loadNodes, loadTargets, MultiPicker, SinglePicker, type Picked } from './pickers';
import styles from './planning.module.css';

type IpChoice = 'auto' | 'v4' | 'v6';

export interface JobFormProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (jobs: Job[]) => void;
}

/** POST /jobs: one measurement against one target from up to 50 nodes. */
export function JobForm({ isOpen, onOpenChange, onCreated }: JobFormProps) {
  const t = useT();
  const api = useApiClient();
  const [nodes, setNodes] = useState<Picked[]>([]);
  const [target, setTarget] = useState<Picked | null>(null);
  const [type, setType] = useState<string>('ping');
  const [ip, setIp] = useState<IpChoice>('auto');
  const [repeat, setRepeat] = useState('1');
  const [retries, setRetries] = useState('0');
  const [priority, setPriority] = useState('70');
  const [timeout, setTimeoutMs] = useState('10000');
  const [validity, setValidity] = useState('15');
  const [errors, setErrors] = useState<FieldErrors>({});

  // A dialog that opens starts empty. Adjusted during render, not in an effect.
  const [wasOpen, setWasOpen] = useState(isOpen);
  if (isOpen !== wasOpen) {
    setWasOpen(isOpen);
    if (isOpen) reset();
  }

  function reset() {
    setNodes([]);
    setTarget(null);
    setType('ping');
    setIp('auto');
    setRepeat('1');
    setRetries('0');
    setPriority('70');
    setTimeoutMs('10000');
    setValidity('15');
    setErrors({});
  }

  // Only the types the chosen target allows.
  const allowed = target?.protocols?.filter(isMeasurementType) ?? [...MEASUREMENT_TYPES];
  const types = allowed.length > 0 ? allowed : [...MEASUREMENT_TYPES];
  const chosenType = types.includes(type as (typeof types)[number]) ? type : (types[0] ?? 'ping');

  const submit = async () => {
    const found: FieldErrors = {};
    if (nodes.length === 0) found.node_ids = t('opsPlanning.jobs.form.nodesRequired');
    if (!target) found.target_id = t('opsPlanning.jobs.form.targetRequired');
    const minutes = numberOrNull(validity) ?? 15;
    if (minutes < 1 || minutes > LIMITS.maxJobValidityMin)
      found.not_after = t('opsPlanning.jobs.form.validityHint');
    if (Object.keys(found).length > 0 || !target) throw new FormCheck(found);
    const body: JobCreate = {
      node_ids: nodes.map((node) => node.id),
      target_id: target.id,
      measurement_type: chosenType,
      ip_version: ip === 'v4' ? 4 : ip === 'v6' ? 6 : 0,
      repeat: numberOrNull(repeat) ?? 1,
      max_retries: numberOrNull(retries) ?? 0,
      priority: numberOrNull(priority) ?? 70,
      timeout_ms: numberOrNull(timeout) ?? 10000,
      not_after: new Date(Date.now() + minutes * 60_000).toISOString(),
    };
    const created = await api.admin.jobs.create(body);
    onCreated(created.data);
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={t('opsPlanning.jobs.form.title')}
      description={t('opsPlanning.jobs.form.hint')}
      submitLabel={t('opsPlanning.jobs.form.submit')}
      size="lg"
      onSubmit={submit}
      onFieldErrors={setErrors}
    >
      <MultiPicker
        label={t('opsPlanning.jobs.form.nodes')}
        placeholder={t('opsPlanning.jobs.form.nodesPlaceholder')}
        load={loadNodes}
        value={nodes}
        onChange={setNodes}
        max={LIMITS.maxJobNodes}
        emptyText={t('opsPlanning.jobs.form.nodesEmpty')}
        removeLabel={(name) => t('opsPlanning.jobs.form.removeNode', { name })}
        description={
          nodes.length >= LIMITS.maxJobNodes
            ? t('opsPlanning.jobs.form.nodesLimit')
            : t('opsPlanning.jobs.form.nodesHint')
        }
        errorMessage={errors.node_ids}
        isRequired
      />
      <div className={opsStyles.grid}>
        <SinglePicker
          label={t('opsPlanning.jobs.form.target')}
          placeholder={t('opsPlanning.jobs.form.targetPlaceholder')}
          load={loadTargets}
          value={target}
          onChange={setTarget}
          errorMessage={errors.target_id}
          isRequired
        />
        <Select
          label={t('opsPlanning.jobs.form.type')}
          items={types.map((entry) => ({ id: entry, label: t(`opsPlanning.type.${entry}`) }))}
          selectedKey={chosenType}
          onSelectionChange={setType}
          description={target ? t('opsPlanning.jobs.form.typeHint') : undefined}
          errorMessage={errors.measurement_type}
        />
      </div>
      <div className={styles.picker}>
        <span className={styles.label}>{t('opsPlanning.jobs.form.ipVersion')}</span>
        <SegmentedControl
          aria-label={t('opsPlanning.jobs.form.ipVersion')}
          options={[
            { id: 'auto', label: t('opsPlanning.ipVersion.auto') },
            { id: 'v4', label: t('opsPlanning.ipVersion.v4') },
            { id: 'v6', label: t('opsPlanning.ipVersion.v6') },
          ]}
          value={ip}
          onChange={setIp}
        />
        {errors.ip_version ? <p className={opsStyles.hint}>{errors.ip_version}</p> : null}
      </div>
      <div className={opsStyles.grid}>
        <Input
          label={t('opsPlanning.jobs.form.repeat')}
          type="number"
          inputMode="numeric"
          value={repeat}
          onChange={setRepeat}
          description={t('opsPlanning.jobs.form.repeatHint')}
          errorMessage={errors.repeat}
        />
        <Input
          label={t('opsPlanning.jobs.form.retries')}
          type="number"
          inputMode="numeric"
          value={retries}
          onChange={setRetries}
          description={t('opsPlanning.jobs.form.retriesHint')}
          errorMessage={errors.max_retries}
        />
        <Input
          label={t('opsPlanning.jobs.form.priority')}
          type="number"
          inputMode="numeric"
          value={priority}
          onChange={setPriority}
          description={t('opsPlanning.planForm.priorityHint')}
          errorMessage={errors.priority}
        />
        <Input
          label={t('opsPlanning.jobs.form.timeoutMs')}
          type="number"
          inputMode="numeric"
          value={timeout}
          onChange={setTimeoutMs}
          errorMessage={errors.timeout_ms}
        />
        <Input
          label={t('opsPlanning.jobs.form.validity')}
          type="number"
          inputMode="numeric"
          value={validity}
          onChange={setValidity}
          description={t('opsPlanning.jobs.form.validityHint')}
          errorMessage={errors.not_after ?? errors.not_before}
        />
      </div>
    </FormDialog>
  );
}

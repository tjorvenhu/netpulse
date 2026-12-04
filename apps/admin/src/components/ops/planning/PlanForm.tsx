'use client';

import { FlaskConical } from 'lucide-react';
import { useEffect, useState } from 'react';

import {
  toApiError,
  type MeasurementPlan,
  type PlanInput,
  type PlanSimulation,
} from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Banner, Button, Checkbox, Input, Select, Switch, Textarea } from '@netpulse/ui';

import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { numberOrNull, splitList } from '@/components/ops/form';
import opsStyles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import {
  BUCKETS,
  MEASUREMENT_TYPES,
  NETWORK_TYPES,
  SELECTABLE_TRUST,
  TARGET_CATEGORIES,
} from './constants';
import { loadTargets, MultiPicker, type Picked } from './pickers';
import styles from './planning.module.css';
import { SimulationResult } from './SimulationResult';

interface Draft {
  name: string;
  description: string;
  type: string;
  interval: string;
  timeout: string;
  priority: string;
  bucket: string;
  categories: string[];
  targets: Picked[];
  tags: string;
  countries: string;
  nodeCountries: string;
  networkTypes: string[];
  minTrust: string;
  requireIpv6: boolean;
  perTarget: string;
  minAsns: string;
  maxDistance: string;
  v4: boolean;
  v6: boolean;
  params: string;
}

const ANY = 'any';

function draftOf(plan: MeasurementPlan | null): Draft {
  if (!plan) {
    return {
      name: '',
      description: '',
      type: 'ping',
      interval: '300',
      timeout: '10000',
      priority: '50',
      bucket: 'regional',
      categories: [],
      targets: [],
      tags: '',
      countries: '',
      nodeCountries: '',
      networkTypes: [],
      minTrust: ANY,
      requireIpv6: false,
      perTarget: '5',
      minAsns: '2',
      maxDistance: '',
      v4: true,
      v6: true,
      params: '',
    };
  }
  const ts = plan.target_selector;
  const ns = plan.node_selector;
  return {
    name: plan.name,
    description: plan.description,
    type: plan.measurement_type,
    interval: String(plan.interval_sec),
    timeout: String(plan.timeout_ms),
    priority: String(plan.priority),
    bucket: plan.bucket,
    categories: ts.categories ?? [],
    targets: (ts.target_ids ?? []).map((id) => ({ id, name: id })),
    tags: (ts.tags ?? []).join(', '),
    countries: (ts.countries ?? []).join(', '),
    nodeCountries: (ns.countries ?? []).join(', '),
    networkTypes: ns.network_types ?? [],
    minTrust: ns.min_trust ?? ANY,
    requireIpv6: ns.require_ipv6 === true,
    perTarget: String(plan.nodes_per_target),
    minAsns: String(plan.min_distinct_asns),
    maxDistance: plan.max_distance_km === null ? '' : String(plan.max_distance_km),
    v4: plan.ip_versions.includes(4),
    v6: plan.ip_versions.includes(6),
    params: Object.keys(plan.params).length === 0 ? '' : JSON.stringify(plan.params, null, 2),
  };
}

function toggle(list: string[], value: string, on: boolean): string[] {
  return on ? [...list, value] : list.filter((entry) => entry !== value);
}

export interface PlanFormProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  /** The plan to edit. Null creates a new draft. */
  plan: MeasurementPlan | null;
  onSaved: (plan: MeasurementPlan) => void;
}

/** Create or edit a measurement plan, with a check of its effect before saving. */
export function PlanForm({ isOpen, onOpenChange, plan, onSaved }: PlanFormProps) {
  const t = useT();
  const api = useApiClient();
  const [draft, setDraft] = useState<Draft>(() => draftOf(plan));
  const [errors, setErrors] = useState<FieldErrors>({});
  const [simulation, setSimulation] = useState<PlanSimulation | null>(null);
  const [simulationError, setSimulationError] = useState<string | null>(null);
  const [simulating, setSimulating] = useState(false);

  // A dialog that opens starts from the plan. Adjusted during render, not in an effect.
  const [opened, setOpened] = useState<{ isOpen: boolean; plan: MeasurementPlan | null }>({
    isOpen: false,
    plan: null,
  });
  if (opened.isOpen !== isOpen || opened.plan !== plan) {
    setOpened({ isOpen, plan });
    if (isOpen) {
      setDraft(draftOf(plan));
      setErrors({});
      setSimulation(null);
      setSimulationError(null);
    }
  }

  useEffect(() => {
    if (!isOpen) return undefined;
    // Names of single targets: the plan stores only their ids.
    const ids = plan?.target_selector.target_ids ?? [];
    if (ids.length === 0) return undefined;
    const controller = new AbortController();
    void Promise.all(
      ids.map((id) =>
        api.admin.targets.get(id, { signal: controller.signal }).then(
          (envelope) => ({ id, name: envelope.data.name }),
          () => ({ id, name: id }),
        ),
      ),
    ).then((targets) => {
      if (!controller.signal.aborted) setDraft((current) => ({ ...current, targets }));
    });
    return () => controller.abort();
  }, [isOpen, plan, api]);

  const set = <K extends keyof Draft>(key: K, value: Draft[K]) =>
    setDraft((current) => ({ ...current, [key]: value }));

  const build = (): PlanInput => {
    const found: FieldErrors = {};
    let params: Record<string, unknown> = {};
    if (draft.params.trim() !== '') {
      try {
        const parsed: unknown = JSON.parse(draft.params);
        if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed))
          throw new Error('not an object');
        params = parsed as Record<string, unknown>;
      } catch {
        found.params = t('opsPlanning.planForm.paramsInvalid');
      }
    }
    const countries = splitList(draft.countries).map((code) => code.toUpperCase());
    const tags = splitList(draft.tags);
    if (draft.categories.length + draft.targets.length + countries.length + tags.length === 0) {
      found.target_selector = t('opsPlanning.planForm.targetsRequired');
    }
    if (!draft.v4 && !draft.v6) found.ip_versions = t('opsPlanning.planForm.ipRequired');
    if (Object.keys(found).length > 0) throw new FormCheck(found);

    const nodeCountries = splitList(draft.nodeCountries).map((code) => code.toUpperCase());
    const groups = plan?.node_selector.group_ids ?? [];
    const body: PlanInput = {
      name: draft.name.trim(),
      description: draft.description.trim(),
      measurement_type: draft.type,
      params,
      interval_sec: numberOrNull(draft.interval) ?? 0,
      timeout_ms: numberOrNull(draft.timeout) ?? 0,
      priority: numberOrNull(draft.priority) ?? 0,
      bucket: draft.bucket,
      target_selector: {
        ...(draft.categories.length > 0 ? { categories: draft.categories } : {}),
        ...(draft.targets.length > 0
          ? { target_ids: draft.targets.map((target) => target.id) }
          : {}),
        ...(tags.length > 0 ? { tags } : {}),
        ...(countries.length > 0 ? { countries } : {}),
      },
      node_selector: {
        ...(groups.length > 0 ? { group_ids: groups } : {}),
        ...(nodeCountries.length > 0 ? { countries: nodeCountries } : {}),
        ...(draft.networkTypes.length > 0 ? { network_types: draft.networkTypes } : {}),
        ...(draft.minTrust !== ANY ? { min_trust: draft.minTrust } : {}),
        ...(draft.requireIpv6 ? { require_ipv6: true } : {}),
      },
      nodes_per_target: numberOrNull(draft.perTarget) ?? 0,
      min_distinct_asns: numberOrNull(draft.minAsns) ?? 0,
      max_distance_km: numberOrNull(draft.maxDistance),
      ip_versions: [...(draft.v4 ? [4] : []), ...(draft.v6 ? [6] : [])],
    };
    return body;
  };

  const submit = async () => {
    const body = build();
    const saved = plan
      ? await api.admin.plans.update(plan.id, body)
      : await api.admin.plans.create(body);
    onSaved(saved.data);
  };

  const simulate = async () => {
    setSimulationError(null);
    let body: PlanInput;
    try {
      body = build();
    } catch (cause) {
      if (cause instanceof FormCheck) setErrors(cause.errors);
      return;
    }
    setSimulating(true);
    try {
      const result = await api.admin.plans.simulate(plan ? { ...body, id: plan.id } : body);
      setSimulation(result.data);
    } catch (cause) {
      const apiError = toApiError(cause);
      setErrors(apiError.fieldErrors);
      setSimulation(null);
      setSimulationError(apiError.problem.detail || t('opsPlanning.simulation.failed'));
    } finally {
      setSimulating(false);
    }
  };

  const typeItems = MEASUREMENT_TYPES.map((type) => ({
    id: type,
    label: t(`opsPlanning.type.${type}`),
  }));
  const bucketItems = BUCKETS.map((bucket) => ({ id: bucket, label: t(`state.bucket.${bucket}`) }));
  const trustItems = [
    { id: ANY, label: t('opsPlanning.planForm.minTrustAny') },
    ...SELECTABLE_TRUST.map((level) => ({ id: level, label: t(`state.trust.${level}`) })),
  ];

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={
        plan
          ? t('opsPlanning.planForm.editTitle', { name: plan.name })
          : t('opsPlanning.planForm.createTitle')
      }
      description={plan ? undefined : t('opsPlanning.planForm.createHint')}
      submitLabel={
        plan ? t('opsPlanning.planForm.submitEdit') : t('opsPlanning.planForm.submitCreate')
      }
      successMessage={
        plan ? t('opsPlanning.plans.done.saved') : t('opsPlanning.plans.done.created')
      }
      size="lg"
      onSubmit={submit}
      onFieldErrors={setErrors}
    >
      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('opsPlanning.planForm.general')}</legend>
        <div className={opsStyles.grid}>
          <Input
            label={t('opsPlanning.planForm.name')}
            value={draft.name}
            onChange={(value) => set('name', value)}
            isRequired
            maxLength={120}
            errorMessage={errors.name}
            autoFocus
          />
          <Select
            label={t('opsPlanning.planForm.type')}
            items={typeItems}
            selectedKey={draft.type}
            onSelectionChange={(key) => set('type', key)}
            isDisabled={plan !== null}
            description={plan ? t('opsPlanning.planForm.typeFixed') : undefined}
            errorMessage={errors.measurement_type}
          />
          <div className={opsStyles.full}>
            <Textarea
              label={t('opsPlanning.planForm.description')}
              value={draft.description}
              onChange={(value) => set('description', value)}
              rows={2}
              maxLength={2000}
              errorMessage={errors.description}
            />
          </div>
        </div>
      </fieldset>

      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('opsPlanning.planForm.timing')}</legend>
        <div className={opsStyles.grid}>
          <Input
            label={t('opsPlanning.planForm.intervalSec')}
            type="number"
            inputMode="numeric"
            value={draft.interval}
            onChange={(value) => set('interval', value)}
            description={t('opsPlanning.planForm.intervalHint')}
            errorMessage={errors.interval_sec}
          />
          <Input
            label={t('opsPlanning.planForm.timeoutMs')}
            type="number"
            inputMode="numeric"
            value={draft.timeout}
            onChange={(value) => set('timeout', value)}
            description={t('opsPlanning.planForm.timeoutHint')}
            errorMessage={errors.timeout_ms}
          />
          <Input
            label={t('opsPlanning.planForm.priority')}
            type="number"
            inputMode="numeric"
            value={draft.priority}
            onChange={(value) => set('priority', value)}
            description={t('opsPlanning.planForm.priorityHint')}
            errorMessage={errors.priority}
          />
          <Select
            label={t('opsPlanning.planForm.bucket')}
            items={bucketItems}
            selectedKey={draft.bucket}
            onSelectionChange={(key) => set('bucket', key)}
            errorMessage={errors.bucket}
          />
        </div>
      </fieldset>

      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('opsPlanning.planForm.targets')}</legend>
        <div>
          <span className={styles.label}>{t('opsPlanning.selector.categories')}</span>
          <div className={styles.checks}>
            {TARGET_CATEGORIES.map((category) => (
              <Checkbox
                key={category}
                size="sm"
                isSelected={draft.categories.includes(category)}
                onChange={(on) => set('categories', toggle(draft.categories, category, on))}
              >
                {t(`state.targetCategory.${category}`)}
              </Checkbox>
            ))}
          </div>
        </div>
        <MultiPicker
          label={t('opsPlanning.selector.targetIds')}
          placeholder={t('opsPlanning.campaigns.form.targetsPlaceholder')}
          load={loadTargets}
          value={draft.targets}
          onChange={(value) => set('targets', value)}
          max={500}
          emptyText={t('opsPlanning.campaigns.form.targetsEmpty')}
          removeLabel={(name) => t('opsPlanning.campaigns.form.removeTarget', { name })}
          errorMessage={errors['target_selector.target_ids']}
        />
        <div className={opsStyles.grid}>
          <Input
            label={t('opsPlanning.selector.countries')}
            value={draft.countries}
            onChange={(value) => set('countries', value)}
            description={t('opsPlanning.selector.countriesHint')}
            errorMessage={errors['target_selector.countries']}
          />
          <Input
            label={t('opsPlanning.selector.tags')}
            value={draft.tags}
            onChange={(value) => set('tags', value)}
            description={t('opsPlanning.selector.tagsHint')}
            errorMessage={errors['target_selector.tags']}
          />
        </div>
        {errors.target_selector || errors['target_selector.categories'] ? (
          <Banner tone="crit">
            {errors.target_selector ?? errors['target_selector.categories']}
          </Banner>
        ) : null}
      </fieldset>

      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('opsPlanning.planForm.nodes')}</legend>
        <div className={opsStyles.grid}>
          <Input
            label={t('opsPlanning.planForm.nodesPerTarget')}
            type="number"
            inputMode="numeric"
            value={draft.perTarget}
            onChange={(value) => set('perTarget', value)}
            errorMessage={errors.nodes_per_target}
          />
          <Input
            label={t('opsPlanning.planForm.minAsns')}
            type="number"
            inputMode="numeric"
            value={draft.minAsns}
            onChange={(value) => set('minAsns', value)}
            errorMessage={errors.min_distinct_asns}
          />
          <Input
            label={t('opsPlanning.planForm.maxDistance')}
            type="number"
            inputMode="numeric"
            value={draft.maxDistance}
            onChange={(value) => set('maxDistance', value)}
            description={t('opsPlanning.planForm.maxDistanceHint')}
            errorMessage={errors.max_distance_km}
          />
          <Select
            label={t('opsPlanning.selector.minTrust')}
            items={trustItems}
            selectedKey={draft.minTrust}
            onSelectionChange={(key) => set('minTrust', key)}
            errorMessage={errors['node_selector.min_trust']}
          />
          <Input
            label={t('opsPlanning.selector.countries')}
            value={draft.nodeCountries}
            onChange={(value) => set('nodeCountries', value)}
            description={t('opsPlanning.selector.countriesHint')}
            errorMessage={errors['node_selector.countries']}
          />
          <div>
            <span className={styles.label}>{t('opsPlanning.planForm.ipVersions')}</span>
            <div className={styles.checks}>
              <Checkbox
                size="sm"
                isSelected={draft.v4}
                onChange={(on) => set('v4', on)}
                isInvalid={Boolean(errors.ip_versions)}
              >
                {t('opsPlanning.ipVersion.v4')}
              </Checkbox>
              <Checkbox
                size="sm"
                isSelected={draft.v6}
                onChange={(on) => set('v6', on)}
                isInvalid={Boolean(errors.ip_versions)}
              >
                {t('opsPlanning.ipVersion.v6')}
              </Checkbox>
            </div>
            {errors.ip_versions ? <p className={opsStyles.hint}>{errors.ip_versions}</p> : null}
          </div>
        </div>
        <div>
          <span className={styles.label}>{t('opsPlanning.selector.networkTypes')}</span>
          <div className={styles.checks}>
            {NETWORK_TYPES.map((type) => (
              <Checkbox
                key={type}
                size="sm"
                isSelected={draft.networkTypes.includes(type)}
                onChange={(on) => set('networkTypes', toggle(draft.networkTypes, type, on))}
              >
                {`${type} ${t(`state.networkType.${type}`)}`}
              </Checkbox>
            ))}
          </div>
        </div>
        <Switch isSelected={draft.requireIpv6} onChange={(on) => set('requireIpv6', on)}>
          {t('opsPlanning.selector.requireIpv6')}
        </Switch>
        <Textarea
          label={t('opsPlanning.planForm.params')}
          value={draft.params}
          onChange={(value) => set('params', value)}
          rows={3}
          mono
          description={t('opsPlanning.planForm.paramsHint')}
          errorMessage={errors.params}
        />
      </fieldset>

      <div className={styles.row}>
        <span className={styles.label}>{t('opsPlanning.simulation.hint')}</span>
        <Button iconStart={<FlaskConical />} loading={simulating} onPress={() => void simulate()}>
          {simulating ? t('opsPlanning.planForm.simulating') : t('opsPlanning.planForm.simulate')}
        </Button>
      </div>
      {simulationError ? <Banner tone="crit">{simulationError}</Banner> : null}
      {simulation ? <SimulationResult result={simulation} /> : null}
    </FormDialog>
  );
}

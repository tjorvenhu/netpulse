'use client';

import { useState } from 'react';

import type { Campaign, CampaignInput } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Checkbox, Input, Select, Switch } from '@netpulse/ui';

import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { fromLocalInput, numberOrNull, splitList, toLocalInput } from '@/components/ops/form';
import opsStyles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import {
  CAMPAIGN_KINDS,
  LIMITS,
  MEASUREMENT_TYPES,
  NETWORK_TYPES,
  SELECTABLE_TRUST,
} from './constants';
import { loadTargets, MultiPicker, type Picked } from './pickers';
import styles from './planning.module.css';

const ANY = 'any';

function toggle(list: string[], value: string, on: boolean): string[] {
  return on ? [...list, value] : list.filter((entry) => entry !== value);
}

export interface CampaignFormProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  /** The campaign to edit. Null creates a new one. */
  campaign: Campaign | null;
  onSaved: (campaign: Campaign) => void;
}

/** Create or edit a campaign: targets, type, node selection and its time window. */
export function CampaignForm({ isOpen, onOpenChange, campaign, onSaved }: CampaignFormProps) {
  const t = useT();
  const api = useApiClient();
  const [name, setName] = useState('');
  const [kind, setKind] = useState<string>('manual');
  const [type, setType] = useState<string>('ping');
  const [targets, setTargets] = useState<Picked[]>([]);
  const [startsAt, setStartsAt] = useState('');
  const [endsAt, setEndsAt] = useState('');
  const [maxJobs, setMaxJobs] = useState('200');
  const [countries, setCountries] = useState('');
  const [networkTypes, setNetworkTypes] = useState<string[]>([]);
  const [minTrust, setMinTrust] = useState<string>(ANY);
  const [ipv6, setIpv6] = useState(false);
  const [errors, setErrors] = useState<FieldErrors>({});

  // A dialog that opens starts from the campaign. Adjusted during render, not in an effect.
  const [opened, setOpened] = useState<{ isOpen: boolean; campaign: Campaign | null }>({
    isOpen: false,
    campaign: null,
  });
  if (opened.isOpen !== isOpen || opened.campaign !== campaign) {
    setOpened({ isOpen, campaign });
    if (isOpen) reset();
  }

  function reset() {
    setErrors({});
    setName(campaign?.name ?? '');
    setKind(campaign?.kind ?? 'manual');
    setType(campaign?.measurement_type ?? 'ping');
    setTargets(campaign?.targets.map((target) => ({ id: target.id, name: target.name })) ?? []);
    setStartsAt(toLocalInput(campaign?.starts_at));
    setEndsAt(toLocalInput(campaign?.ends_at ?? new Date(Date.now() + 86_400_000).toISOString()));
    setMaxJobs(String(campaign?.max_jobs ?? 200));
    setCountries((campaign?.node_selector.countries ?? []).join(', '));
    setNetworkTypes(campaign?.node_selector.network_types ?? []);
    setMinTrust(campaign?.node_selector.min_trust ?? ANY);
    setIpv6(campaign?.node_selector.require_ipv6 === true);
  }

  const running = campaign?.status === 'running';

  const submit = async () => {
    const found: FieldErrors = {};
    if (targets.length === 0) found.target_ids = t('opsPlanning.campaigns.form.targetsRequired');
    const ends = fromLocalInput(endsAt);
    if (!ends) found.ends_at = t('opsPlanning.campaigns.form.endsRequired');
    if (Object.keys(found).length > 0) throw new FormCheck(found);
    const nodeCountries = splitList(countries).map((code) => code.toUpperCase());
    const groups = campaign?.node_selector.group_ids ?? [];
    const body: CampaignInput = {
      name: name.trim(),
      kind,
      measurement_type: type,
      target_ids: targets.map((target) => target.id),
      ends_at: ends,
      max_jobs: numberOrNull(maxJobs) ?? 0,
      node_selector: {
        ...(groups.length > 0 ? { group_ids: groups } : {}),
        ...(nodeCountries.length > 0 ? { countries: nodeCountries } : {}),
        ...(networkTypes.length > 0 ? { network_types: networkTypes } : {}),
        ...(minTrust !== ANY ? { min_trust: minTrust } : {}),
        ...(ipv6 ? { require_ipv6: true } : {}),
      },
    };
    // A running campaign keeps its start: the server refuses a change.
    if (!running) body.starts_at = fromLocalInput(startsAt);
    const saved = campaign
      ? await api.admin.campaigns.update(campaign.id, body)
      : await api.admin.campaigns.create(body);
    onSaved(saved.data);
  };

  const trustItems = [
    { id: ANY, label: t('opsPlanning.planForm.minTrustAny') },
    ...SELECTABLE_TRUST.map((level) => ({ id: level, label: t(`state.trust.${level}`) })),
  ];

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={
        campaign
          ? t('opsPlanning.campaigns.form.editTitle', { name: campaign.name })
          : t('opsPlanning.campaigns.form.createTitle')
      }
      description={t('opsPlanning.campaigns.form.hint')}
      submitLabel={
        campaign
          ? t('opsPlanning.campaigns.form.submitEdit')
          : t('opsPlanning.campaigns.form.submitCreate')
      }
      successMessage={
        campaign ? t('opsPlanning.campaigns.done.saved') : t('opsPlanning.campaigns.done.created')
      }
      size="lg"
      onSubmit={submit}
      onFieldErrors={setErrors}
    >
      <div className={opsStyles.grid}>
        <div className={opsStyles.full}>
          <Input
            label={t('opsPlanning.campaigns.form.name')}
            value={name}
            onChange={setName}
            isRequired
            maxLength={120}
            errorMessage={errors.name}
            autoFocus
          />
        </div>
        <Select
          label={t('opsPlanning.campaigns.form.kind')}
          items={CAMPAIGN_KINDS.map((entry) => ({
            id: entry,
            label: t(`opsPlanning.campaigns.kind.${entry}`),
          }))}
          selectedKey={kind}
          onSelectionChange={setKind}
          errorMessage={errors.kind}
        />
        <Select
          label={t('opsPlanning.campaigns.form.type')}
          items={MEASUREMENT_TYPES.map((entry) => ({
            id: entry,
            label: t(`opsPlanning.type.${entry}`),
          }))}
          selectedKey={type}
          onSelectionChange={setType}
          isDisabled={campaign !== null}
          description={campaign ? t('opsPlanning.campaigns.form.typeFixed') : undefined}
          errorMessage={errors.measurement_type}
        />
      </div>
      <MultiPicker
        label={t('opsPlanning.campaigns.form.targets')}
        placeholder={t('opsPlanning.campaigns.form.targetsPlaceholder')}
        load={loadTargets}
        value={targets}
        onChange={setTargets}
        max={LIMITS.maxCampaignTargets}
        emptyText={t('opsPlanning.campaigns.form.targetsEmpty')}
        removeLabel={(target) => t('opsPlanning.campaigns.form.removeTarget', { name: target })}
        description={
          targets.length >= LIMITS.maxCampaignTargets
            ? t('opsPlanning.campaigns.form.targetsLimit')
            : t('opsPlanning.campaigns.form.targetsHint')
        }
        errorMessage={errors.target_ids}
        isRequired
      />
      <div className={opsStyles.grid}>
        <Input
          label={t('opsPlanning.campaigns.form.startsAt')}
          type="datetime-local"
          value={startsAt}
          onChange={setStartsAt}
          isDisabled={running}
          description={
            running
              ? t('opsPlanning.campaigns.form.startsFixed')
              : t('opsPlanning.campaigns.form.startsHint')
          }
          errorMessage={errors.starts_at}
        />
        <Input
          label={t('opsPlanning.campaigns.form.endsAt')}
          type="datetime-local"
          value={endsAt}
          onChange={setEndsAt}
          isRequired
          errorMessage={errors.ends_at}
        />
        <Input
          label={t('opsPlanning.campaigns.form.maxJobs')}
          type="number"
          inputMode="numeric"
          value={maxJobs}
          onChange={setMaxJobs}
          description={t('opsPlanning.campaigns.form.maxJobsHint')}
          errorMessage={errors.max_jobs}
        />
        <Select
          label={t('opsPlanning.selector.minTrust')}
          items={trustItems}
          selectedKey={minTrust}
          onSelectionChange={setMinTrust}
          errorMessage={errors['node_selector.min_trust']}
        />
        <Input
          label={`${t('opsPlanning.selector.nodes')}: ${t('opsPlanning.selector.countries')}`}
          value={countries}
          onChange={setCountries}
          description={t('opsPlanning.selector.countriesHint')}
          errorMessage={errors['node_selector.countries']}
        />
      </div>
      <div>
        <span className={styles.label}>{t('opsPlanning.selector.networkTypes')}</span>
        <div className={styles.checks}>
          {NETWORK_TYPES.map((entry) => (
            <Checkbox
              key={entry}
              size="sm"
              isSelected={networkTypes.includes(entry)}
              onChange={(on) => setNetworkTypes((current) => toggle(current, entry, on))}
            >
              {`${entry} ${t(`state.networkType.${entry}`)}`}
            </Checkbox>
          ))}
        </div>
      </div>
      <Switch isSelected={ipv6} onChange={setIpv6}>
        {t('opsPlanning.selector.requireIpv6')}
      </Switch>
    </FormDialog>
  );
}

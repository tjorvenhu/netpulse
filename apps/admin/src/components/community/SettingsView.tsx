'use client';

import { Save } from 'lucide-react';
import { useState, type FormEvent } from 'react';

import type { AdminCommunitySettings } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Banner, Button, Input, Switch } from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { fieldErrors, type FieldErrors } from '@/components/work/FormDialog';
import { formatTimeInput, parseInteger, parseTime } from '@/components/work/forms';
import { useAction } from '@/components/work/useAction';
import { useT } from '@/i18n/client';

import styles from './community.module.css';

interface Draft {
  leaderboard_enabled: boolean;
  public_profiles_enabled: boolean;
  founding_until: string;
  founding_max_number: string;
  early_adopter_until: string;
  min_node_age_days: string;
  min_account_age_days: string;
  handle_change_interval_days: string;
  recompute_interval_sec: string;
}

function toDraft(settings: AdminCommunitySettings): Draft {
  return {
    leaderboard_enabled: settings.leaderboard_enabled,
    public_profiles_enabled: settings.public_profiles_enabled,
    founding_until: formatTimeInput(settings.founding_until),
    founding_max_number: settings.founding_max_number === null ? '' : String(settings.founding_max_number),
    early_adopter_until: formatTimeInput(settings.early_adopter_until),
    min_node_age_days: String(settings.min_node_age_days),
    min_account_age_days: String(settings.min_account_age_days),
    handle_change_interval_days: String(settings.handle_change_interval_days),
    recompute_interval_sec: settings.recompute_interval_sec === undefined ? '' : String(settings.recompute_interval_sec),
  };
}

const DAY_FIELDS = ['min_node_age_days', 'min_account_age_days', 'handle_change_interval_days'] as const;
const TIME_FIELDS = ['founding_until', 'early_adopter_until'] as const;

/** Turns the draft into a PATCH body with the changed fields, or into errors of the form. */
function toPatch(
  draft: Draft,
  saved: AdminCommunitySettings,
  messages: { time: string; days: string; max: string; interval: string },
): { patch: Partial<AdminCommunitySettings>; errors: FieldErrors } {
  const patch: Partial<AdminCommunitySettings> = {};
  const errors: FieldErrors = {};
  if (draft.leaderboard_enabled !== saved.leaderboard_enabled) patch.leaderboard_enabled = draft.leaderboard_enabled;
  if (draft.public_profiles_enabled !== saved.public_profiles_enabled) patch.public_profiles_enabled = draft.public_profiles_enabled;
  for (const field of TIME_FIELDS) {
    const value = parseTime(draft[field]);
    if (value === undefined) errors[field] = messages.time;
    else if (value !== saved[field] && formatTimeInput(value) !== formatTimeInput(saved[field])) patch[field] = value;
  }
  if (draft.founding_max_number.trim() === '') {
    if (saved.founding_max_number !== null) patch.founding_max_number = null;
  } else {
    const value = parseInteger(draft.founding_max_number, 1, 1_000_000);
    if (value === null) errors.founding_max_number = messages.max;
    else if (value !== saved.founding_max_number) patch.founding_max_number = value;
  }
  for (const field of DAY_FIELDS) {
    const value = parseInteger(draft[field], 0, 365);
    if (value === null) errors[field] = messages.days;
    else if (value !== saved[field]) patch[field] = value;
  }
  if (saved.recompute_interval_sec !== undefined) {
    const value = parseInteger(draft.recompute_interval_sec, 60, 86_400);
    if (value === null) errors.recompute_interval_sec = messages.interval;
    else if (value !== saved.recompute_interval_sec) patch.recompute_interval_sec = value;
  }
  return { patch, errors };
}

export interface SettingsViewProps {
  initial: AdminCommunitySettings;
}

/** The community settings. Everyone with community.read sees them, saving needs settings.write. */
export function SettingsView({ initial }: SettingsViewProps) {
  const t = useT();
  const client = useApiClient();
  const act = useAction();
  const canWrite = useCan('settings.write');
  const [saved, setSaved] = useState(initial);
  const [draft, setDraft] = useState(() => toDraft(initial));
  const [serverErrors, setServerErrors] = useState<FieldErrors>({});
  const [pending, setPending] = useState(false);

  const { patch, errors: localErrors } = toPatch(draft, saved, {
    time: t('community.settings.invalidTime'),
    days: t('work.invalidNumber', { min: 0, max: 365 }),
    max: t('work.invalidNumber', { min: 1, max: 1_000_000 }),
    interval: t('work.invalidNumber', { min: 60, max: 86_400 }),
  });
  const errors = { ...serverErrors, ...localErrors };
  const changed = Object.keys(patch).length > 0;
  const valid = Object.keys(localErrors).length === 0;

  const set = <K extends keyof Draft>(field: K, value: Draft[K]) => {
    setDraft((current) => ({ ...current, [field]: value }));
    setServerErrors((current) => {
      if (!(field in current)) return current;
      const next = { ...current };
      delete next[field];
      return next;
    });
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!canWrite || !changed || !valid || pending) return;
    setPending(true);
    const result = await act(() => client.admin.community.settings.update(patch), {
      success: t('community.settings.saved'),
      failure: t('community.settings.failed'),
    });
    setPending(false);
    if (result.ok) {
      setSaved(result.envelope.data);
      setDraft(toDraft(result.envelope.data));
      setServerErrors({});
    } else {
      setServerErrors(fieldErrors(result.problem));
    }
  };

  const text = (field: Exclude<keyof Draft, 'leaderboard_enabled' | 'public_profiles_enabled'>, label: string, hint: string) => (
    <Input
      label={label}
      description={hint}
      value={draft[field]}
      onChange={(value) => set(field, value)}
      errorMessage={errors[field]}
      isReadOnly={!canWrite}
      inputMode={TIME_FIELDS.includes(field as (typeof TIME_FIELDS)[number]) ? 'text' : 'numeric'}
    />
  );

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      {!canWrite ? <Banner tone="info">{t('community.settings.noPermission')}</Banner> : null}

      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('community.settings.rankings')}</legend>
        <Switch
          isSelected={draft.leaderboard_enabled}
          onChange={(value) => set('leaderboard_enabled', value)}
          isDisabled={!canWrite}
          description={t('community.settings.leaderboardHint')}
        >
          {t('community.settings.leaderboard')}
        </Switch>
        <Switch
          isSelected={draft.public_profiles_enabled}
          onChange={(value) => set('public_profiles_enabled', value)}
          isDisabled={!canWrite}
          description={t('community.settings.publicProfilesHint')}
        >
          {t('community.settings.publicProfiles')}
        </Switch>
      </fieldset>

      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('community.settings.limited')}</legend>
        <div className={styles.row}>
          {text('founding_until', t('community.settings.foundingUntil'), t('community.settings.timeHint'))}
          {text('founding_max_number', t('community.settings.foundingMax'), t('community.settings.foundingMaxHint'))}
        </div>
        <div className={styles.row}>
          {text('early_adopter_until', t('community.settings.earlyAdopterUntil'), t('community.settings.timeHint'))}
        </div>
      </fieldset>

      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('community.settings.rules')}</legend>
        <div className={styles.row}>
          {text('min_node_age_days', t('community.settings.minNodeAge'), t('community.settings.daysHint'))}
          {text('min_account_age_days', t('community.settings.minAccountAge'), t('community.settings.daysHint'))}
          {text('handle_change_interval_days', t('community.settings.handleInterval'), t('community.settings.daysHint'))}
        </div>
        {saved.recompute_interval_sec !== undefined ? (
          <div className={styles.row}>
            {text('recompute_interval_sec', t('community.settings.recomputeInterval'), t('community.settings.recomputeIntervalHint'))}
          </div>
        ) : null}
      </fieldset>

      {canWrite ? (
        <div className={styles.headActions}>
          <Button type="submit" variant="primary" iconStart={<Save />} loading={pending} isDisabled={!changed || !valid}>
            {t('community.settings.save')}
          </Button>
          {!changed ? <span className={styles.note}>{t('community.settings.unchanged')}</span> : null}
        </div>
      ) : null}
    </form>
  );
}

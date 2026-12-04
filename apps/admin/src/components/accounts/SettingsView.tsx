'use client';

import { ArrowRight, Save } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, Setting } from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import {
  Button,
  CodeBlock,
  Input,
  Link,
  Section,
  Select,
  Tag,
  TimeAgo,
  type SelectItem,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { parseInteger } from '@/components/work/forms';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import { useAccountNames } from './parts';

type Translate = ReturnType<typeof useT>;

const GROUPS = ['scheduler', 'enrollment', 'agent', 'public', 'retention'] as const;
const BUCKETS = [
  'regional',
  'global_reference',
  'supra_regional',
  'diagnostic',
  'node_to_node',
] as const;
/** The ranges of backend/internal/adminapi/manage/settings.go. */
const RANGES: Record<string, [number, number]> = {
  'scheduler.interval_sec': [10, 3600],
  'agent.heartbeat_interval_sec': [10, 600],
  'public.min_cell_nodes': [2, 50],
};
/** Where a setting that is read only here is changed. */
const SCHEDULER = { href: '/scheduler', label: 'emergencyLink', reason: 'viaScheduler' } as const;
const STORAGE = { href: '/storage', label: 'storageLink', reason: 'viaStorage' } as const;
const ELSEWHERE: Record<string, typeof SCHEDULER | typeof STORAGE> = {
  'scheduler.emergency_stop': SCHEDULER,
  'retention.raw_days': STORAGE,
  'retention.agg_1m_days': STORAGE,
  'retention.agg_5m_days': STORAGE,
  'retention.agg_1h_days': STORAGE,
};

const msgKey = (key: string) => key.replace(/\./g, '_');

function title(t: Translate, setting: Setting): string {
  return t.dynamic(`accounts.settings.key.${msgKey(setting.key)}`, undefined, setting.key);
}

function hint(t: Translate, setting: Setting): string {
  return t.dynamic(`accounts.settings.hint.${msgKey(setting.key)}`, undefined, setting.description);
}

function percent(value: number): string {
  return String(Math.round(value * 1000) / 10);
}

function shown(t: Translate, setting: Setting, value: unknown): string {
  if (value === null || value === undefined) return t('accounts.settings.builtIn');
  if (typeof value === 'boolean')
    return value ? t('accounts.settings.on') : t('accounts.settings.off');
  if (setting.key === 'scheduler.bucket_shares' && typeof value === 'object') {
    return BUCKETS.map(
      (bucket) =>
        `${t(`accounts.settings.bucket.${bucket}`)} ${percent(Number((value as Record<string, unknown>)[bucket] ?? 0))} %`,
    ).join(', ');
  }
  return typeof value === 'object' ? JSON.stringify(value) : String(value);
}

export interface SettingsViewProps {
  initial: Envelope<Setting[]> | undefined;
}

/** System settings, each with a form of its type. A save sends one key; the server checks it like every PATCH. */
export function SettingsView({ initial }: SettingsViewProps) {
  const t = useT();
  const query = useQuery<Setting[]>(
    'admin/settings',
    (api, signal) => api.admin.settings.list({ signal }),
    {
      fallbackData: initial,
    },
  );
  const nameOf = useAccountNames();
  const settings = query.data;

  const groups = useMemo(() => {
    const out = new Map<string, Setting[]>();
    for (const setting of settings ?? []) {
      const prefix = setting.key.split('.')[0] ?? '';
      const group = (GROUPS as readonly string[]).includes(prefix) ? prefix : 'other';
      out.set(group, [...(out.get(group) ?? []), setting]);
    }
    return [...out];
  }, [settings]);

  return (
    <div className={styles.settingsGrid}>
      <p className={workStyles.note}>{t('accounts.settings.intro')}</p>
      {groups.map(([group, entries]) => (
        <Section
          key={group}
          title={t.dynamic(`accounts.settings.group.${group}`, undefined, group)}
          level={2}
        >
          <div>
            {entries.map((setting) => (
              <SettingRow
                key={`${setting.key}:${JSON.stringify(setting.value)}:${setting.updated_at ?? ''}`}
                setting={setting}
                changedBy={nameOf(setting.updated_by)}
                onSaved={query.write}
              />
            ))}
          </div>
        </Section>
      ))}
    </div>
  );
}

interface SettingRowProps {
  setting: Setting;
  changedBy: string | null;
  onSaved: (envelope: Envelope<Setting[]>) => void;
}

function SettingRow({ setting, changedBy, onSaved }: SettingRowProps) {
  const t = useT();
  const canWrite = useCan('settings.write');
  const elsewhere = ELSEWHERE[setting.key];
  const editable = setting.editable && canWrite;

  return (
    <div className={styles.setting}>
      <div className={styles.settingText}>
        <h3 className={styles.settingTitle}>{title(t, setting)}</h3>
        <span className={styles.settingKey}>{setting.key}</span>
        <p className={styles.fieldHint}>{hint(t, setting)}</p>
        <div className={styles.settingMeta}>
          {setting.affects_plans ? (
            <Tag size="sm">{t('accounts.settings.affectsPlans')}</Tag>
          ) : null}
          {!setting.editable ? <Tag size="sm">{t('accounts.settings.readOnly')}</Tag> : null}
          {setting.updated_at ? (
            <span>
              {changedBy
                ? t('accounts.settings.changedBy', { name: changedBy })
                : t('accounts.settings.changed')}{' '}
              <TimeAgo at={setting.updated_at} />
            </span>
          ) : (
            <span>{t('accounts.settings.notStored')}</span>
          )}
        </div>
      </div>
      <div className={styles.settingControl}>
        {editable ? (
          <SettingForm setting={setting} onSaved={onSaved} />
        ) : (
          <>
            {setting.type === 'object' && setting.key !== 'scheduler.bucket_shares' ? (
              <CodeBlock
                code={JSON.stringify(setting.value, null, 2)}
                language="json"
                copy={false}
              />
            ) : (
              <strong>{shown(t, setting, setting.value)}</strong>
            )}
            {!setting.editable && (elsewhere || setting.read_only_reason) ? (
              <p className={styles.fieldHint}>
                {elsewhere ? t(`accounts.settings.${elsewhere.reason}`) : setting.read_only_reason}
              </p>
            ) : null}
            {!setting.editable && elsewhere ? (
              <Link href={elsewhere.href}>
                <span className={styles.mark}>
                  {t(`accounts.settings.${elsewhere.label}`)}
                  <ArrowRight aria-hidden="true" />
                </span>
              </Link>
            ) : null}
          </>
        )}
      </div>
    </div>
  );
}

function SettingForm({
  setting,
  onSaved,
}: {
  setting: Setting;
  onSaved: (envelope: Envelope<Setting[]>) => void;
}) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const save = async (value: unknown) => {
    setPending(true);
    setError(null);
    const result = await act(() => api.admin.settings.update({ [setting.key]: value }), {
      confirm: setting.affects_plans
        ? {
            title: t('accounts.settings.plansTitle'),
            description: t('accounts.settings.plansText'),
            confirmLabel: t('accounts.settings.plansConfirm'),
          }
        : undefined,
      success: t('accounts.settings.saved'),
      failure: t('accounts.settings.failed'),
    });
    setPending(false);
    if (result.ok) onSaved(result.envelope);
    else if (result.problem) {
      setError(
        result.problem.errors?.find((entry) => entry.field === setting.key)?.message ??
          result.problem.detail ??
          null,
      );
    }
  };

  if (setting.type === 'boolean')
    return <BooleanForm setting={setting} pending={pending} error={error} onSave={save} />;
  if (setting.type === 'integer')
    return <IntegerForm setting={setting} pending={pending} error={error} onSave={save} />;
  if (setting.key === 'scheduler.bucket_shares')
    return <SharesForm setting={setting} pending={pending} error={error} onSave={save} />;
  return (
    <>
      <CodeBlock code={JSON.stringify(setting.value, null, 2)} language="json" copy={false} />
      <p className={styles.fieldHint}>
        {t('accounts.settings.unknownKey', { type: setting.type })}
      </p>
    </>
  );
}

interface FormProps {
  setting: Setting;
  pending: boolean;
  error: string | null;
  onSave: (value: unknown) => Promise<void>;
}

function SaveButton({ pending, disabled }: { pending: boolean; disabled: boolean }) {
  const t = useT();
  return (
    <span className={workStyles.actions}>
      <Button
        type="submit"
        size="sm"
        variant="primary"
        iconStart={<Save />}
        loading={pending}
        isDisabled={disabled}
      >
        {t('common.save')}
      </Button>
    </span>
  );
}

function BooleanForm({ setting, pending, error, onSave }: FormProps) {
  const t = useT();
  const current = typeof setting.value === 'boolean' ? (setting.value ? 'on' : 'off') : null;
  const [draft, setDraft] = useState<string | null>(current);
  const items: SelectItem[] = [
    { id: 'on', label: t('accounts.settings.on') },
    { id: 'off', label: t('accounts.settings.off') },
  ];
  return (
    <form
      className={styles.settingControl}
      onSubmit={(event) => {
        event.preventDefault();
        if (draft !== null) void onSave(draft === 'on');
      }}
    >
      <Select
        aria-label={title(t, setting)}
        items={items}
        selectedKey={draft}
        onSelectionChange={setDraft}
        placeholder={t('accounts.settings.builtIn')}
        errorMessage={error ?? undefined}
        fullWidth
      />
      <SaveButton pending={pending} disabled={draft === null || draft === current} />
    </form>
  );
}

function IntegerForm({ setting, pending, error, onSave }: FormProps) {
  const t = useT();
  const [min, max] = RANGES[setting.key] ?? [Number.MIN_SAFE_INTEGER, Number.MAX_SAFE_INTEGER];
  const current = typeof setting.value === 'number' ? String(setting.value) : '';
  const [draft, setDraft] = useState(current);
  const parsed = parseInteger(draft, min, max);
  const placeholder =
    typeof setting.default === 'number'
      ? t('accounts.settings.defaultValue', { value: setting.default })
      : t('accounts.settings.builtIn');
  return (
    <form
      className={styles.settingControl}
      onSubmit={(event) => {
        event.preventDefault();
        if (parsed !== null) void onSave(parsed);
      }}
    >
      <Input
        aria-label={title(t, setting)}
        value={draft}
        onChange={setDraft}
        inputMode="numeric"
        placeholder={placeholder}
        errorMessage={
          error ??
          (draft !== '' && parsed === null ? t('work.invalidNumber', { min, max }) : undefined)
        }
      />
      <SaveButton pending={pending} disabled={parsed === null || draft.trim() === current} />
    </form>
  );
}

function SharesForm({ setting, pending, error, onSave }: FormProps) {
  const t = useT();
  const stored = (
    typeof setting.value === 'object' && setting.value !== null ? setting.value : {}
  ) as Record<string, unknown>;
  const initial = Object.fromEntries(
    BUCKETS.map((bucket) => [
      bucket,
      typeof stored[bucket] === 'number' ? percent(stored[bucket] as number) : '',
    ]),
  ) as Record<string, string>;
  const [draft, setDraft] = useState(initial);
  const values = BUCKETS.map((bucket) => {
    const text = (draft[bucket] ?? '').trim().replace(',', '.');
    const value = /^\d+(\.\d+)?$/.test(text) ? Number(text) : Number.NaN;
    return value >= 0 && value <= 100 ? value : Number.NaN;
  });
  const sum = values.reduce((total, value) => total + value, 0);
  const valid = values.every((value) => Number.isFinite(value)) && Math.abs(sum - 100) <= 0.1;
  const changed = BUCKETS.some((bucket) => (draft[bucket] ?? '') !== initial[bucket]);
  return (
    <form
      className={styles.settingControl}
      onSubmit={(event) => {
        event.preventDefault();
        if (!valid) return;
        const raw = values.map((value) => value / 100);
        const total = raw.reduce((a, b) => a + b, 0);
        void onSave(
          Object.fromEntries(
            BUCKETS.map((bucket, index) => [
              bucket,
              Math.round(((raw[index] ?? 0) / total) * 10000) / 10000,
            ]),
          ),
        );
      }}
    >
      <div className={styles.shares}>
        {BUCKETS.map((bucket) => (
          <Input
            key={bucket}
            label={t(`accounts.settings.bucket.${bucket}`)}
            value={draft[bucket] ?? ''}
            onChange={(value) => setDraft((current) => ({ ...current, [bucket]: value }))}
            inputMode="decimal"
            suffix="%"
            size="sm"
          />
        ))}
      </div>
      <p className={styles.fieldHint} aria-live="polite">
        {Number.isFinite(sum)
          ? t('accounts.settings.sharesSum', { sum: Math.round(sum * 10) / 10 })
          : null}
        {Number.isFinite(sum) && !valid ? ` ${t('accounts.settings.sharesInvalid')}` : null}
      </p>
      {error ? <p className={styles.fieldHint}>{error}</p> : null}
      <SaveButton pending={pending} disabled={!valid || !changed} />
    </form>
  );
}

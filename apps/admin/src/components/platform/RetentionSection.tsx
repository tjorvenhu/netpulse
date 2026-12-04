'use client';

import { Settings2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { RetentionPatch, RetentionResult, RetentionSetting } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  DataTable,
  Input,
  NoData,
  Section,
  TimeAgo,
  useConfirm,
  useToast,
  type DataTableColumn,
} from '@netpulse/ui';

import { FormDialog } from '@/components/work/FormDialog';
import { useKeepOpen } from '@/components/work/useKeepOpen';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { StateLabel } from './parts';
import styles from './platform.module.css';
import {
  appliedDiffers,
  CHAIN_KEYS,
  isUnlimited,
  planRetention,
  retentionBody,
  type RetentionEdit,
} from './retention';

type Translate = ReturnType<typeof useT>;

/** "retention.raw_days" to "raw_days", the key of its name in the dictionary. */
function retentionName(t: Translate, key: string): string {
  return t.dynamic(
    `platform.storage.retentionKeys.${key.replace(/^retention\./, '')}`,
    undefined,
    key,
  );
}

/** Days of a setting as words: "7 days", or "Without limit" for 0 of a setting that allows it. */
function daysText(t: Translate, setting: RetentionSetting, days: number): string {
  return isUnlimited(setting, days)
    ? t('platform.storage.noTtl')
    : t('platform.storage.days', { count: days });
}

function rangeText(t: Translate, setting: RetentionSetting): string {
  return setting.min_days === 0
    ? t('platform.storage.rangeUnlimited', { max: setting.max_days })
    : t('platform.storage.range', { min: setting.min_days, max: setting.max_days });
}

export interface RetentionSectionProps {
  settings: RetentionSetting[];
  /** Tables of the ClickHouse database. A setting for another table belongs to PostgreSQL. */
  clickhouseTables: readonly string[];
  demo: boolean | undefined;
  canWrite: boolean;
  /** After a change: the settings as the server applied them. */
  onApplied: (result: RetentionResult) => void;
  /** After a failed change: a part of it may have been applied, so the caller reloads. */
  onFailed: () => void;
}

/** How long each table keeps its rows, and the form to change it for operators with storage.write. */
export function RetentionSection({
  settings,
  clickhouseTables,
  demo,
  canWrite,
  onApplied,
  onFailed,
}: RetentionSectionProps) {
  const t = useT();
  const [changing, setChanging] = useState(false);
  const [result, setResult] = useState<RetentionResult | null>(null);

  return (
    <Section
      id="retention"
      title={t('platform.storage.retention')}
      description={t('platform.storage.retentionText')}
      aside={
        canWrite ? (
          <Button iconStart={<Settings2 />} onPress={() => setChanging(true)}>
            {t('platform.storage.change')}
          </Button>
        ) : null
      }
    >
      {result ? (
        <ResultBanner result={result} settings={settings} onDismiss={() => setResult(null)} />
      ) : null}
      <RetentionTable settings={settings} clickhouseTables={clickhouseTables} demo={demo} />
      {canWrite && changing ? (
        <RetentionForm
          settings={settings}
          clickhouseTables={clickhouseTables}
          onClose={() => setChanging(false)}
          onDone={(next) => {
            setResult(next);
            onApplied(next);
          }}
          onFailed={onFailed}
        />
      ) : null}
    </Section>
  );
}

function RetentionTable({
  settings,
  clickhouseTables,
  demo,
}: {
  settings: RetentionSetting[];
  clickhouseTables: readonly string[];
  demo: boolean | undefined;
}) {
  const t = useT();
  const columns = useMemo<DataTableColumn<RetentionSetting>[]>(
    () => [
      {
        id: 'key',
        header: t('platform.storage.retentionColumns.setting'),
        accessor: (row) => retentionName(t, row.key),
        hideable: false,
        width: 200,
      },
      {
        id: 'table',
        header: t('platform.storage.retentionColumns.table'),
        accessor: (row) => row.table,
        mono: true,
        width: 140,
      },
      {
        id: 'database',
        header: t('platform.storage.retentionColumns.database'),
        accessor: (row) => (clickhouseTables.includes(row.table) ? 'clickhouse' : 'postgres'),
        cell: (row) =>
          clickhouseTables.includes(row.table)
            ? t('platform.storage.clickhouse')
            : t('platform.storage.postgres'),
        width: 120,
      },
      {
        id: 'days',
        header: t('platform.storage.retentionColumns.days'),
        accessor: (row) => row.days,
        cell: (row) => daysText(t, row, row.days),
        align: 'end',
        width: 120,
      },
      {
        id: 'applied',
        header: t('platform.storage.retentionColumns.applied'),
        accessor: (row) => row.applied_days,
        cell: (row) => {
          const differs = appliedDiffers(row);
          if (differs === null || row.applied_days === null) return <NoData />;
          return differs ? (
            <StateLabel
              state="warning"
              label={t('platform.storage.appliedDiffers', {
                days: daysText(t, row, row.applied_days),
              })}
            />
          ) : (
            <StateLabel state="completed" label={t('platform.storage.appliedAsSet')} />
          );
        },
        width: 190,
      },
      {
        id: 'range',
        header: t('platform.storage.retentionColumns.range'),
        accessor: (row) => row.max_days,
        cell: (row) => rangeText(t, row),
        width: 240,
      },
      {
        id: 'source',
        header: t('platform.storage.retentionColumns.source'),
        accessor: (row) => row.stored,
        cell: (row) =>
          row.stored ? (
            t('platform.storage.stored')
          ) : (
            <span className={workStyles.quiet}>
              {t('platform.storage.defaultValue', { days: daysText(t, row, row.default_days) })}
            </span>
          ),
        width: 190,
      },
      {
        id: 'updated_at',
        header: t('platform.storage.retentionColumns.updated'),
        accessor: (row) => row.updated_at,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
      },
    ],
    [t, clickhouseTables],
  );
  return (
    <DataTable
      aria-label={t('platform.storage.retention')}
      columns={columns}
      rows={settings}
      getRowId={(row) => row.key}
      demo={demo}
      hideToolbar
    />
  );
}

function ResultBanner({
  result,
  settings,
  onDismiss,
}: {
  result: RetentionResult;
  settings: RetentionSetting[];
  onDismiss: () => void;
}) {
  const t = useT();
  const words = (key: string, days: number) => {
    const setting = settings.find((entry) => entry.key === key);
    return setting ? daysText(t, setting, days) : t('platform.storage.days', { count: days });
  };
  return (
    <Banner tone="ok" title={t('platform.storage.resultTitle')} onDismiss={onDismiss}>
      <ul className={workStyles.notes}>
        {result.changed.map((change) => (
          <li key={change.key}>
            {t('platform.storage.resultLine', {
              name: retentionName(t, change.key),
              from: words(change.key, change.from_days),
              to: words(change.key, change.to_days),
            })}
          </li>
        ))}
        {result.notes.map((note) => (
          <li key={note}>{note}</li>
        ))}
      </ul>
    </Banner>
  );
}

function RetentionForm({
  settings,
  clickhouseTables,
  onClose,
  onDone,
  onFailed,
}: {
  settings: RetentionSetting[];
  clickhouseTables: readonly string[];
  onClose: () => void;
  onDone: (result: RetentionResult) => void;
  onFailed: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const confirm = useConfirm();
  const { keepOpen, changeOpen } = useKeepOpen((open) => {
    if (!open) onClose();
  });
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(settings.map((setting) => [setting.key, String(setting.days)])),
  );
  const [local, setLocal] = useState<Record<string, string>>({});

  const plan = planRetention(settings, values);
  const shorter = plan.changes.filter((change) => change.shorter);
  const groups = [
    {
      id: 'chain',
      title: t('platform.storage.chainTitle'),
      text: t('platform.storage.chainText'),
      keys: (key: string) => CHAIN_KEYS.includes(key),
    },
    {
      id: 'other',
      title: t('platform.storage.otherTitle'),
      text: null,
      keys: (key: string) => !CHAIN_KEYS.includes(key),
    },
  ];

  const submit = async () => {
    const errors: Record<string, string> = {};
    for (const key of plan.invalid) {
      const setting = settings.find((entry) => entry.key === key);
      if (setting)
        errors[key] = t('work.invalidNumber', { min: setting.min_days, max: setting.max_days });
    }
    setLocal(errors);
    if (plan.invalid.length > 0) throw new Error(t('work.failed'));
    if (plan.changes.length === 0) return;

    const ok = await confirm({
      title:
        shorter.length > 0
          ? t('platform.storage.confirmDeleteTitle')
          : t('platform.storage.confirmTitle'),
      description: (
        <ConfirmText changes={plan.changes} shorter={shorter} clickhouseTables={clickhouseTables} />
      ),
      confirmLabel:
        shorter.length > 0 ? t('platform.storage.confirmDelete') : t('platform.storage.confirm'),
      tone: shorter.length > 0 ? 'danger' : 'default',
    });
    if (!ok) {
      keepOpen();
      return;
    }
    try {
      const result = await api.admin.storage.retention(
        retentionBody(plan.changes) as Partial<RetentionPatch>,
      );
      toast.ok(t('platform.storage.changed'));
      onDone(result.data);
    } catch (error) {
      // A refused ALTER can come after other tables were changed: show what the server has now.
      onFailed();
      throw error;
    }
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={changeOpen}
      title={t('platform.storage.changeTitle')}
      description={t('platform.storage.changeText')}
      submitLabel={t('platform.storage.apply')}
      tone={shorter.length > 0 ? 'danger' : 'primary'}
      onSubmit={submit}
      canSubmit={plan.changes.length > 0 || plan.invalid.length > 0}
      size="lg"
    >
      {(server) => {
        const errors = { ...server, ...local };
        return (
          <>
            {plan.changes.length === 0 && plan.invalid.length === 0 ? (
              <p className={workStyles.note}>{t('platform.storage.nothingChanged')}</p>
            ) : shorter.length > 0 ? (
              <Banner tone="warn" title={t('platform.storage.deletesTitle')}>
                {t('platform.storage.deletesText', {
                  tables: shorter.map((change) => change.setting.table).join(', '),
                })}
              </Banner>
            ) : null}
            {groups.map((group) => (
              <fieldset key={group.id} className={styles.fieldGroup}>
                <legend>{group.title}</legend>
                {group.text ? <p className={workStyles.note}>{group.text}</p> : null}
                {settings
                  .filter((setting) => group.keys(setting.key))
                  .map((setting) => (
                    <Input
                      key={setting.key}
                      label={t('platform.storage.daysField', {
                        name: retentionName(t, setting.key),
                      })}
                      description={t('platform.storage.daysHint', {
                        range: rangeText(t, setting),
                        default: daysText(t, setting, setting.default_days),
                      })}
                      value={values[setting.key] ?? ''}
                      onChange={(value) =>
                        setValues((current) => ({ ...current, [setting.key]: value }))
                      }
                      errorMessage={errors[setting.key]}
                      inputMode="numeric"
                      mono
                    />
                  ))}
              </fieldset>
            ))}
          </>
        );
      }}
    </FormDialog>
  );
}

/** The body of the confirmation: every change, then in plain words what shortening deletes. */
function ConfirmText({
  changes,
  shorter,
  clickhouseTables,
}: {
  changes: RetentionEdit[];
  shorter: RetentionEdit[];
  clickhouseTables: readonly string[];
}) {
  const t = useT();
  const inClickHouse = shorter.some((change) => clickhouseTables.includes(change.setting.table));
  const inPostgres = shorter.some((change) => !clickhouseTables.includes(change.setting.table));
  return (
    <div className={workStyles.form}>
      <ul className={workStyles.notes}>
        {changes.map((change) => (
          <li key={change.setting.key}>
            {t('platform.storage.resultLine', {
              name: retentionName(t, change.setting.key),
              from: daysText(t, change.setting, change.setting.days),
              to: daysText(t, change.setting, change.days),
            })}
          </li>
        ))}
      </ul>
      {shorter.length > 0 ? (
        <p>
          {t('platform.storage.confirmShorter', {
            tables: shorter.map((change) => change.setting.table).join(', '),
          })}
          {inClickHouse ? ` ${t('platform.storage.confirmClickHouse')}` : null}
          {inPostgres ? ` ${t('platform.storage.confirmAuditLog')}` : null}
        </p>
      ) : (
        <p>{t('platform.storage.confirmLonger')}</p>
      )}
    </div>
  );
}

'use client';

import { Settings2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  ClickHouseTable,
  Envelope,
  PostgresTable,
  Problem,
  RetentionPatch,
  RetentionResult,
  RetentionSetting,
  Series,
  Storage,
} from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  DataTable,
  Input,
  NoData,
  PageHeader,
  Panel,
  Section,
  Stat,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
} from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useCan } from '@/components/shell/session';
import { FormDialog, type FieldErrors } from '@/components/work/FormDialog';
import { parseInteger } from '@/components/work/forms';
import { ProblemView } from '@/components/work/ProblemView';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { ServerNotes } from './parts';
import styles from './platform.module.css';

const REFRESH_MS = 60_000;

/** "retention.raw_days" to "raw_days", the key of its name in the dictionary. */
function shortKey(key: string): string {
  return key.replace(/^retention\./, '');
}

function useRetentionName() {
  const t = useT();
  return (key: string) => t.dynamic(`platform.storage.retentionKeys.${shortKey(key)}`, undefined, key);
}

export interface StorageViewProps {
  initial: Envelope<Storage> | undefined;
  problem: Problem | null;
}

export function StorageView({ initial, problem }: StorageViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const canWrite = useCan('storage.write');
  const { data, meta, error, reload, write } = useQuery('admin/storage', (client, signal) => client.admin.storage.get({ signal }), {
    fallbackData: initial,
    refreshInterval: REFRESH_MS,
  });
  const failed = error?.problem ?? (data === undefined ? problem : null);
  const [changing, setChanging] = useState(false);
  const [result, setResult] = useState<RetentionResult | null>(null);

  const growth = useMemo<Series[]>(
    () =>
      data
        ? [
            {
              key: 'bytes',
              label: t('platform.storage.growthSeries'),
              unit: 'bytes',
              points: data.clickhouse.growth.map((day) => ({ t: `${day.day}T00:00:00Z`, v: day.bytes_on_disk })),
            },
          ]
        : [],
    [data, t],
  );

  const applied = (next: RetentionResult) => {
    setResult(next);
    if (data && meta) write({ data: { ...data, retention: next.retention }, meta });
    void reload();
  };

  return (
    <>
      <PageHeader
        title={t('routes.storage.title')}
        description={t('routes.storage.description')}
        actions={
          canWrite && data ? (
            <Button iconStart={<Settings2 />} onPress={() => setChanging(true)}>
              {t('platform.storage.change')}
            </Button>
          ) : null
        }
        demo={meta?.demo}
      />
      {failed && data === undefined ? (
        <ProblemView problem={failed} onRetry={() => void reload()} />
      ) : data ? (
        <>
          <Section title={t('platform.storage.clickhouse')} description={t('platform.storage.clickhouseText', { database: data.clickhouse.database })}>
            <div className={styles.stats}>
              <Stat label={t('platform.storage.onDisk')} value={data.clickhouse.bytes_on_disk} format={fmt.bytes} />
              <Stat label={t('platform.storage.uncompressed')} value={data.clickhouse.uncompressed_bytes} format={fmt.bytes} />
              <Stat
                label={t('platform.storage.compression')}
                value={data.clickhouse.compression_ratio}
                format={(v) => ({ value: fmt.decimal(v, 1), unit: ': 1' })}
              />
              <Stat label={t('platform.storage.rows')} value={data.clickhouse.rows} unit="compact" />
            </div>
          </Section>
          <Section title={t('platform.storage.growth')} description={t('platform.storage.growthText')} level={3}>
            <Panel padded={false} demo={meta?.demo}>
              <TimeSeriesChart aria-label={t('platform.storage.growth')} series={growth} height={200} demo={meta?.demo} />
            </Panel>
          </Section>
          <Section title={t('platform.storage.tables', { database: data.clickhouse.database })} level={3}>
            <ClickHouseTables tables={data.clickhouse.tables} demo={meta?.demo} />
          </Section>
          <Section title={t('platform.storage.retention')} description={t('platform.storage.retentionText')}>
            {result ? <ResultBanner result={result} onDismiss={() => setResult(null)} /> : null}
            <RetentionTable settings={data.retention} demo={meta?.demo} />
          </Section>
          <Section title={t('platform.storage.postgres')} description={t('platform.storage.postgresText', { database: data.postgres.database })}>
            <div className={styles.stats}>
              <Stat label={t('platform.storage.databaseSize')} value={data.postgres.database_bytes} format={fmt.bytes} />
            </div>
            <PostgresTables tables={data.postgres.tables} demo={meta?.demo} />
          </Section>
          <ServerNotes notes={data.notes} />
          {canWrite ? (
            <RetentionDialog
              isOpen={changing}
              onOpenChange={setChanging}
              settings={data.retention}
              onDone={applied}
            />
          ) : null}
        </>
      ) : (
        <Panel busy>
          <NoData />
        </Panel>
      )}
    </>
  );
}

function ClickHouseTables({ tables, demo }: { tables: ClickHouseTable[]; demo: boolean | undefined }) {
  const t = useT();
  const fmt = useFormatters();
  const columns = useMemo<DataTableColumn<ClickHouseTable>[]>(
    () => [
      { id: 'name', header: t('platform.storage.columns.name'), accessor: (row) => row.name, mono: true, sortable: true, hideable: false, width: 180 },
      {
        id: 'rows',
        header: t('platform.storage.columns.rows'),
        accessor: (row) => row.rows,
        cell: (row) => <Value value={row.rows} unit="compact" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'bytes_on_disk',
        header: t('platform.storage.columns.onDisk'),
        accessor: (row) => row.bytes_on_disk,
        cell: (row) => <Value value={row.bytes_on_disk} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 120,
      },
      {
        id: 'uncompressed_bytes',
        header: t('platform.storage.columns.uncompressed'),
        accessor: (row) => row.uncompressed_bytes,
        cell: (row) => <Value value={row.uncompressed_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 130,
      },
      {
        id: 'compression_ratio',
        header: t('platform.storage.columns.ratio'),
        accessor: (row) => row.compression_ratio,
        cell: (row) => <Value value={row.compression_ratio} format={(v) => ({ value: fmt.decimal(v, 1), unit: ': 1' })} />,
        align: 'end',
        sortable: true,
        width: 120,
      },
      {
        id: 'parts',
        header: t('platform.storage.columns.parts'),
        accessor: (row) => row.parts,
        cell: (row) => <Value value={row.parts} />,
        align: 'end',
        sortable: true,
        width: 80,
      },
      {
        id: 'ttl_days',
        header: t('platform.storage.columns.ttl'),
        accessor: (row) => row.ttl_days,
        cell: (row) =>
          row.ttl_days === null ? (
            <span className={workStyles.quiet}>{t('platform.storage.noTtl')}</span>
          ) : (
            t('platform.storage.days', { count: row.ttl_days })
          ),
        sortable: true,
        width: 120,
      },
    ],
    [t, fmt],
  );
  return (
    <DataTable
      aria-label={t('platform.storage.tables', { database: 'ClickHouse' })}
      columns={columns}
      rows={tables}
      getRowId={(row) => row.name}
      defaultSort={{ id: 'bytes_on_disk', desc: true }}
      demo={demo}
      hideToolbar
    />
  );
}

function PostgresTables({ tables, demo }: { tables: PostgresTable[]; demo: boolean | undefined }) {
  const t = useT();
  const columns = useMemo<DataTableColumn<PostgresTable>[]>(
    () => [
      { id: 'name', header: t('platform.storage.columns.name'), accessor: (row) => row.name, mono: true, sortable: true, hideable: false, width: 220 },
      {
        id: 'rows_estimate',
        header: t('platform.storage.columns.rowsEstimate'),
        accessor: (row) => row.rows_estimate,
        cell: (row) => <Value value={row.rows_estimate} unit="compact" />,
        align: 'end',
        sortable: true,
        width: 150,
      },
      {
        id: 'total_bytes',
        header: t('platform.storage.columns.total'),
        accessor: (row) => row.total_bytes,
        cell: (row) => <Value value={row.total_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'table_bytes',
        header: t('platform.storage.columns.table'),
        accessor: (row) => row.table_bytes,
        cell: (row) => <Value value={row.table_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
      {
        id: 'index_bytes',
        header: t('platform.storage.columns.index'),
        accessor: (row) => row.index_bytes,
        cell: (row) => <Value value={row.index_bytes} unit="bytes" />,
        align: 'end',
        sortable: true,
        width: 110,
      },
    ],
    [t],
  );
  return (
    <DataTable
      aria-label={t('platform.storage.tables', { database: 'PostgreSQL' })}
      columns={columns}
      rows={tables}
      getRowId={(row) => row.name}
      defaultSort={{ id: 'total_bytes', desc: true }}
      demo={demo}
      hideToolbar
    />
  );
}

function RetentionTable({ settings, demo }: { settings: RetentionSetting[]; demo: boolean | undefined }) {
  const t = useT();
  const name = useRetentionName();
  const columns = useMemo<DataTableColumn<RetentionSetting>[]>(
    () => [
      { id: 'key', header: t('platform.storage.retentionColumns.setting'), accessor: (row) => name(row.key), hideable: false, width: 200 },
      { id: 'table', header: t('platform.storage.retentionColumns.table'), accessor: (row) => row.table, mono: true, width: 140 },
      {
        id: 'days',
        header: t('platform.storage.retentionColumns.days'),
        accessor: (row) => row.days,
        cell: (row) => t('platform.storage.days', { count: row.days }),
        align: 'end',
        width: 110,
      },
      {
        id: 'range',
        header: t('platform.storage.retentionColumns.range'),
        accessor: (row) => row.max_days,
        cell: (row) => t('platform.storage.range', { min: row.min_days, max: row.max_days }),
        width: 140,
      },
      {
        id: 'source',
        header: t('platform.storage.retentionColumns.source'),
        accessor: (row) => row.stored,
        cell: (row) =>
          row.stored ? t('platform.storage.stored') : <span className={workStyles.quiet}>{t('platform.storage.defaultValue', { days: row.default_days })}</span>,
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
    [t, name],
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

function ResultBanner({ result, onDismiss }: { result: RetentionResult; onDismiss: () => void }) {
  const t = useT();
  const name = useRetentionName();
  return (
    <Banner tone="ok" title={t('platform.storage.resultTitle')} onDismiss={onDismiss}>
      <ul className={workStyles.notes}>
        {result.changed.map((change) => (
          <li key={change.key}>
            {t('platform.storage.resultLine', { name: name(change.key), from: change.from_days, to: change.to_days })}
          </li>
        ))}
        {result.notes.map((note) => (
          <li key={note}>{note}</li>
        ))}
      </ul>
    </Banner>
  );
}

function RetentionDialog({
  isOpen,
  onOpenChange,
  settings,
  onDone,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  settings: RetentionSetting[];
  onDone: (result: RetentionResult) => void;
}) {
  return isOpen ? <RetentionForm settings={settings} onClose={() => onOpenChange(false)} onDone={onDone} /> : null;
}

function RetentionForm({
  settings,
  onClose,
  onDone,
}: {
  settings: RetentionSetting[];
  onClose: () => void;
  onDone: (result: RetentionResult) => void;
}) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const name = useRetentionName();
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(settings.map((setting) => [setting.key, String(setting.days)])),
  );
  const [local, setLocal] = useState<FieldErrors>({});

  // What the form would send: changed values only. Text that is not a whole number counts as unchanged here
  // and is caught on submit.
  const changes = settings.flatMap((setting) => {
    const days = parseInteger(values[setting.key] ?? '', 0, Number.MAX_SAFE_INTEGER);
    return days !== null && days !== setting.days ? [{ setting, days }] : [];
  });
  const shorter = changes.some(({ setting, days }) => days < setting.days);

  const submit = async () => {
    const errors: FieldErrors = {};
    const body: Record<string, number> = {};
    for (const setting of settings) {
      const days = parseInteger(values[setting.key] ?? '', setting.min_days, setting.max_days);
      if (days === null) errors[setting.key] = t('work.invalidNumber', { min: setting.min_days, max: setting.max_days });
      else if (days !== setting.days) body[setting.key] = days;
    }
    setLocal(errors);
    if (Object.keys(errors).length > 0) throw new Error(t('work.failed'));
    const result = await api.admin.storage.retention(body as Partial<RetentionPatch>);
    toast.ok(t('platform.storage.changed'));
    onDone(result.data);
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => (open ? undefined : onClose())}
      title={t('platform.storage.changeTitle')}
      description={t('platform.storage.changeText')}
      submitLabel={t('platform.storage.confirm')}
      tone={shorter ? 'danger' : 'primary'}
      onSubmit={submit}
      canSubmit={changes.length > 0}
    >
      {(server) => {
        const errors = { ...server, ...local };
        return (
          <>
            {changes.length === 0 ? (
              <p className={workStyles.note}>{t('platform.storage.nothingChanged')}</p>
            ) : (
              <Banner tone={shorter ? 'warn' : 'info'} title={t('platform.storage.confirmTitle')}>
                {shorter ? t('platform.storage.confirmShorter') : t('platform.storage.confirmLonger')}
              </Banner>
            )}
            {settings.map((setting) => (
              <Input
                key={setting.key}
                label={t('platform.storage.daysField', { name: name(setting.key) })}
                description={t('platform.storage.daysHint', {
                  min: setting.min_days,
                  max: setting.max_days,
                  default: setting.default_days,
                })}
                value={values[setting.key] ?? ''}
                onChange={(value) => setValues((current) => ({ ...current, [setting.key]: value }))}
                errorMessage={errors[setting.key]}
                mono
              />
            ))}
          </>
        );
      }}
    </FormDialog>
  );
}

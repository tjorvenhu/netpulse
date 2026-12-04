'use client';

import { useEffect, useMemo, useState } from 'react';

import type { Envelope, LogEntry, Logs } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  DataTable,
  FilterBar,
  Input,
  Link,
  PageHeader,
  SegmentedControl,
  Tag,
  TimeAgo,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { ServerNotes, StateLabel } from './parts';
import styles from './platform.module.css';

const SOURCES = ['audit', 'node'] as const;
const SEVERITIES = ['info', 'warning', 'critical'] as const;
const RANGES = ['1h', '24h', '7d', 'all'] as const;
type RangeId = (typeof RANGES)[number];
const RANGE_MS: Record<RangeId, number | null> = { '1h': 3_600_000, '24h': 86_400_000, '7d': 604_800_000, all: null };
const PAGE_SIZE = 50;
const NODE_DEBOUNCE_MS = 400;

/** The logs route pages over an object. The table takes the entries, the notes are kept aside. */
function entriesOf(envelope: Envelope<Logs>): Envelope<LogEntry[]> {
  return { ...envelope, data: envelope.data.entries };
}

export interface LogsViewProps {
  initial: Envelope<Logs> | undefined;
}

export function LogsView({ initial }: LogsViewProps) {
  const t = useT();
  const [notes, setNotes] = useState<string[]>(initial?.data.notes ?? []);
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const [range, setRange] = useState<RangeId>('all');
  // The start of the range is fixed when it is chosen, so the list key does not change on every render.
  const [from, setFrom] = useState<string | undefined>(undefined);
  const [nodeDraft, setNodeDraft] = useState('');
  const [node, setNode] = useState('');

  useEffect(() => {
    const timer = setTimeout(() => setNode(nodeDraft.trim()), NODE_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [nodeDraft]);

  const params = useMemo(
    () => ({ source: filters.source, severity: filters.severity, node: node || undefined, from }),
    [filters, node, from],
  );
  const firstPage = useMemo(() => (initial ? entriesOf(initial) : undefined), [initial]);
  const { table } = useListTable(
    'admin/logs',
    (client, request, signal) =>
      client.admin.logs({ ...params, cursor: request.cursor, limit: request.limit }, { signal }).then((envelope) => {
        setNotes(envelope.data.notes);
        return entriesOf(envelope);
      }),
    { initial: firstPage, params, pageSize: PAGE_SIZE },
  );

  const changeRange = (next: RangeId) => {
    setRange(next);
    const span = RANGE_MS[next];
    setFrom(span === null ? undefined : new Date(Date.now() - span).toISOString());
  };

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'source',
        label: t('platform.logs.filters.source'),
        options: SOURCES.map((id) => ({ id, label: t(`platform.logs.source.${id}`) })),
      },
      {
        id: 'severity',
        label: t('platform.logs.filters.severity'),
        options: SEVERITIES.map((id) => ({ id, label: t(`platform.logs.severity.${id}`) })),
      },
    ],
    [t],
  );
  const rangeOptions = useMemo(() => RANGES.map((id) => ({ id, label: id === 'all' ? t('platform.logs.rangeAll') : t(`common.range.${id}`) })), [t]);

  const columns = useMemo<DataTableColumn<LogEntry>[]>(
    () => [
      {
        id: 'at',
        header: t('platform.logs.columns.at'),
        accessor: (row) => row.at,
        cell: (row) => <TimeAgo at={row.at} />,
        hideable: false,
        width: 130,
      },
      {
        id: 'source',
        header: t('platform.logs.columns.source'),
        accessor: (row) => row.source,
        cell: (row) => (
          <Tag size="sm" tone={row.source === 'audit' ? 'accent' : 'neutral'}>
            {t.dynamic(`platform.logs.source.${row.source}`, undefined, row.source)}
          </Tag>
        ),
        width: 100,
      },
      {
        id: 'severity',
        header: t('platform.logs.columns.severity'),
        accessor: (row) => row.severity,
        cell: (row) => (
          <StateLabel state={row.severity} label={t.dynamic(`platform.logs.severity.${row.severity}`, undefined, row.severity)} />
        ),
        width: 120,
      },
      { id: 'kind', header: t('platform.logs.columns.kind'), accessor: (row) => row.kind, mono: true, width: 190 },
      {
        id: 'message',
        header: t('platform.logs.columns.message'),
        accessor: (row) => row.message,
        cell: (row) => (
          <span className={styles.message} title={row.message}>
            {row.message}
          </span>
        ),
        minWidth: 240,
      },
      {
        id: 'node',
        header: t('platform.logs.columns.node'),
        accessor: (row) => row.node_name ?? row.node_id,
        cell: (row) =>
          row.node_id ? (
            <Link href={`/nodes/${encodeURIComponent(row.node_id)}`} variant="quiet" mono>
              {row.node_name ?? row.node_id}
            </Link>
          ) : null,
        width: 200,
      },
      {
        id: 'actor',
        header: t('platform.logs.columns.actor'),
        accessor: (row) => row.actor,
        cell: (row) => (row.actor ? row.actor : <span className={workStyles.quiet}>{t('platform.logs.system')}</span>),
        width: 200,
      },
    ],
    [t],
  );

  return (
    <>
      <PageHeader title={t('routes.logs.title')} description={t('routes.logs.description')} demo={table.demo} />
      <DataTable
        {...table}
        aria-label={t('platform.logs.list')}
        columns={columns}
        getRowId={(row) => row.id}
        toolbar={
          <FilterBar filters={filterDefs} value={filters} onChange={setFilters}>
            <span className={styles.toolbar}>
              <SegmentedControl
                aria-label={t('platform.logs.range')}
                options={rangeOptions}
                value={range}
                onChange={(value) => changeRange(value as RangeId)}
                size="sm"
              />
              <span className={styles.nodeField}>
                <Input
                  aria-label={t('platform.logs.node')}
                  placeholder={t('platform.logs.nodePlaceholder')}
                  value={nodeDraft}
                  onChange={setNodeDraft}
                  size="sm"
                  mono
                  clearable
                />
              </span>
            </span>
          </FilterBar>
        }
        emptyTitle={t('platform.logs.empty')}
        emptyDescription={t('platform.logs.emptyText')}
      />
      <ServerNotes notes={notes} level={2} />
    </>
  );
}

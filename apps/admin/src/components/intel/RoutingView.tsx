'use client';

import { Pencil, Plus, Trash } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';

import type {
  AdminRoutingEvent,
  Envelope,
  Problem,
  AdminRoutingEventListParams,
  WatchlistEntry,
  WatchlistListParams,
} from '@netpulse/api-client';
import { renderText } from '@netpulse/i18n';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import {
  AsnLabel,
  Button,
  CountryLabel,
  DataTable,
  FilterBar,
  IconButton,
  Input,
  PageHeader,
  SegmentedControl,
  Tabs,
  Tag,
  TimeAgo,
  useToast,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import { parseAsnList } from '@/components/work/forms';
import { ProblemView } from '@/components/work/ProblemView';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './intel.module.css';
import { formProblem, listFailure, SeverityLabel, SEVERITIES, useWord } from './shared';

const KINDS = [
  'origin_change',
  'mass_withdrawal',
  'leak_suspected',
  'rpki_invalid',
  'visibility_loss',
  'new_prefix',
  'instability',
  'path_change',
] as const;
const RPKI = ['valid', 'invalid', 'not_found', 'unknown'] as const;
const RANGES = ['24h', '7d', '30d'] as const;
type RangeKey = (typeof RANGES)[number];
type TabKey = 'events' | 'watchlist';

export interface RoutingViewProps {
  initialEvents: Envelope<AdminRoutingEvent[]> | undefined;
  eventsProblem: Problem | undefined;
  initialWatchlist: Envelope<WatchlistEntry[]> | undefined;
  watchlistProblem: Problem | undefined;
}

/** Routing events of the BGP feed and the prefixes the engine watches. */
export function RoutingView({ initialEvents, eventsProblem, initialWatchlist, watchlistProblem }: RoutingViewProps) {
  const t = useT();
  const [tab, setTab] = useState<TabKey>('events');
  return (
    <>
      <PageHeader
        title={t('routes.routing.title')}
        description={t('routes.routing.description')}
        demo={initialEvents?.meta.demo ?? initialWatchlist?.meta.demo}
      />
      <Tabs<TabKey>
        aria-label={t('intel.routing.tabs')}
        items={[
          { id: 'events', label: t('intel.routing.events') },
          { id: 'watchlist', label: t('intel.routing.watchlist') },
        ]}
        selectedKey={tab}
        onSelectionChange={setTab}
      >
        {(key) =>
          key === 'events' ? (
            <EventsTab initial={initialEvents} problem={eventsProblem} />
          ) : (
            <WatchlistTab initial={initialWatchlist} problem={watchlistProblem} />
          )
        }
      </Tabs>
    </>
  );
}

function EventsTab({ initial, problem }: { initial: Envelope<AdminRoutingEvent[]> | undefined; problem: Problem | undefined }) {
  const t = useT();
  const word = useWord();
  const [range, setRange] = useState<RangeKey>('7d');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo<AdminRoutingEventListParams>(
    () => ({ range, kind: filters.kind, severity: filters.severity, rpki: filters.rpki }),
    [range, filters],
  );
  const { table, list } = useListTable(
    'admin/routing/events',
    (client, request, signal) => client.admin.routing.events({ ...params, ...request }, { signal }),
    { initial, params },
  );

  const columns = useMemo<DataTableColumn<AdminRoutingEvent>[]>(
    () => [
      {
        id: 'at',
        header: t('intel.routing.columns.at'),
        cell: (row) => <TimeAgo at={row.at} />,
        width: 140,
      },
      {
        id: 'kind',
        header: t('intel.routing.columns.kind'),
        cell: (row) => (
          <span className={styles.inline}>
            {word('state.routing', row.kind)}
            {row.suspected ? <Tag size="sm" tone="warn">{t('intel.routing.suspected')}</Tag> : null}
          </span>
        ),
        hideable: false,
        width: 210,
      },
      {
        id: 'prefix',
        header: t('intel.routing.columns.prefix'),
        accessor: (row) => row.prefix,
        mono: true,
        width: 190,
      },
      {
        id: 'origin',
        header: t('intel.routing.columns.origin'),
        cell: (row) => (row.origin_asn === null ? null : <AsnLabel asn={row.origin_asn} name={row.origin_name} />),
        width: 220,
      },
      {
        id: 'previous',
        header: t('intel.routing.columns.previous'),
        cell: (row) => (row.previous_origin_asn === null ? null : <AsnLabel asn={row.previous_origin_asn} />),
        width: 150,
      },
      {
        id: 'rpki',
        header: t('intel.routing.columns.rpki'),
        cell: (row) => (
          <Tag size="sm" tone={row.rpki === 'invalid' ? 'crit' : 'neutral'}>
            {word('state.rpki', row.rpki)}
          </Tag>
        ),
        width: 120,
      },
      {
        id: 'severity',
        header: t('intel.routing.columns.severity'),
        cell: (row) => <SeverityLabel severity={row.severity} />,
        width: 130,
      },
      {
        id: 'country',
        header: t('intel.incidents.fields.countries'),
        cell: (row) => (row.country ? <CountryLabel code={row.country} /> : null),
        width: 150,
        defaultHidden: true,
      },
      {
        id: 'peers',
        header: t('intel.routing.columns.peers'),
        accessor: (row) => row.peers_seen,
        align: 'end',
        width: 90,
        defaultHidden: true,
      },
      {
        id: 'collectors',
        header: t('intel.routing.columns.collectors'),
        accessor: (row) => (row.collectors.length > 0 ? row.collectors.join(', ') : null),
        mono: true,
        width: 200,
        defaultHidden: true,
      },
      {
        id: 'summary',
        header: t('intel.routing.columns.summary'),
        accessor: (row) => renderText(t, row.summary_text, row.summary) || null,
        minWidth: 200,
        width: 320,
      },
    ],
    [t, word],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'kind',
        label: t('intel.routing.filters.kind'),
        options: KINDS.map((kind) => ({ id: kind, label: t(`state.routing.${kind}`) })),
      },
      {
        id: 'severity',
        label: t('intel.routing.filters.severity'),
        options: SEVERITIES.map((severity) => ({ id: severity, label: t(`state.severity.${severity}`) })),
      },
      {
        id: 'rpki',
        label: t('intel.routing.filters.rpki'),
        options: RPKI.map((state) => ({ id: state, label: t(`state.rpki.${state}`) })),
      },
    ],
    [t],
  );

  const filtered = Object.keys(filters).length > 0;
  const failure = listFailure(list, problem);

  if (failure) return <ProblemView problem={failure} onRetry={list.reload} />;
  return (
    <DataTable
      {...table}
      aria-label={t('intel.routing.eventsLabel')}
      columns={columns}
      getRowId={(row) => `${row.at}|${row.kind}|${row.prefix ?? ''}|${row.origin_asn ?? ''}`}
      storageKey="admin.routing.events"
      toolbar={<FilterBar filters={filterDefs} value={filters} onChange={setFilters} />}
      toolbarEnd={
        <SegmentedControl<RangeKey>
          aria-label={t('intel.routing.range')}
          size="sm"
          options={RANGES.map((id) => ({ id, label: t(`common.range.${id}`) }))}
          value={range}
          onChange={setRange}
        />
      }
      emptyTitle={t('intel.routing.eventsEmpty')}
      emptyDescription={filtered ? t('intel.routing.eventsFiltered') : t('intel.routing.eventsEmptyText')}
      emptyAction={
        filtered ? (
          <Button size="sm" onPress={() => setFilters({})}>
            {t('ui.empty.clearFilters')}
          </Button>
        ) : undefined
      }
    />
  );
}

/** The order of the server without ?sort=, which the first page from the server component has. */
const WATCH_DEFAULT_SORT = { id: 'prefix', desc: false };

function WatchlistTab({ initial, problem }: { initial: Envelope<WatchlistEntry[]> | undefined; problem: Problem | undefined }) {
  const t = useT();
  const word = useWord();
  const api = useApiClient();
  const act = useAction();
  const canWrite = useCan('routing.write');
  const [q, setQ] = useState('');
  const params = useMemo(() => ({ q: q || undefined }), [q]);
  const { table, list } = useListTable(
    'admin/routing/watchlist',
    (client, request, signal) =>
      client.admin.routing.watchlist.list(
        { ...params, ...request, sort: request.sort as WatchlistListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: WATCH_DEFAULT_SORT },
  );
  const { reload } = list;

  // null: closed. An entry: edit it. 'new': add one. The round gives each opening fresh fields.
  const [editing, setEditing] = useState<WatchlistEntry | 'new' | null>(null);
  const [round, setRound] = useState(0);
  const openEditor = useCallback((entry: WatchlistEntry | 'new') => {
    setRound((value) => value + 1);
    setEditing(entry);
  }, []);

  const remove = useCallback(
    async (entry: WatchlistEntry) => {
      const result = await act(() => api.admin.routing.watchlist.remove(entry.id), {
        confirm: {
          title: t('intel.routing.deleteTitle', { prefix: entry.prefix }),
          description: t('intel.routing.deleteText'),
          confirmLabel: t('common.delete'),
          tone: 'danger',
        },
        success: t('intel.routing.deleted', { prefix: entry.prefix }),
        failure: t('intel.routing.deleteFailed'),
      });
      if (result.ok) reload();
    },
    [act, api, t, reload],
  );

  const columns = useMemo<DataTableColumn<WatchlistEntry>[]>(() => {
    const out: DataTableColumn<WatchlistEntry>[] = [
      {
        id: 'prefix',
        header: t('intel.routing.watchColumns.prefix'),
        sortable: true,
        accessor: (row) => row.prefix,
        mono: true,
        hideable: false,
        width: 200,
      },
      {
        id: 'origins',
        header: t('intel.routing.watchColumns.origins'),
        cell: (row) =>
          row.expected_origins.length === 0 ? (
            <span className={styles.quiet}>{t('intel.routing.anyOrigin')}</span>
          ) : (
            <span className={styles.chips}>
              {row.expected_origins.map((asn) => (
                <AsnLabel key={asn} asn={asn} />
              ))}
            </span>
          ),
        width: 240,
      },
      {
        id: 'label',
        header: t('intel.routing.watchColumns.label'),
        sortable: true,
        accessor: (row) => row.label || null,
        minWidth: 180,
        width: 280,
      },
      {
        id: 'origin',
        header: t('intel.routing.watchColumns.origin'),
        sortable: true,
        accessor: (row) => word('intel.origin', row.origin),
        width: 130,
      },
      {
        id: 'updated_at',
        header: t('intel.routing.watchColumns.updated'),
        sortable: true,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
      },
    ];
    if (canWrite) {
      out.push({
        id: 'actions',
        header: t('work.actions'),
        cell: (row) => (
          <span className={styles.cellActions}>
            <IconButton label={t('intel.routing.editEntry', { prefix: row.prefix })} size="sm" onPress={() => openEditor(row)}>
              <Pencil />
            </IconButton>
            <IconButton label={t('intel.routing.deleteEntry', { prefix: row.prefix })} size="sm" onPress={() => void remove(row)}>
              <Trash />
            </IconButton>
          </span>
        ),
        align: 'end',
        hideable: false,
        width: 110,
      });
    }
    return out;
  }, [t, word, canWrite, openEditor, remove]);

  const failure = listFailure(list, problem);

  return (
    <div className="np-stack">
      {canWrite ? (
        <div className={styles.toolbar}>
          <span />
          <Button variant="primary" iconStart={<Plus />} onPress={() => openEditor('new')}>
            {t('intel.routing.add')}
          </Button>
        </div>
      ) : null}
      {failure ? (
        <ProblemView problem={failure} onRetry={reload} />
      ) : (
        <DataTable
          {...table}
          aria-label={t('intel.routing.watchLabel')}
          columns={columns}
          getRowId={(row) => row.id}
          storageKey="admin.routing.watchlist"
          toolbar={
            <FilterBar
              filters={[]}
              value={{}}
              onChange={() => undefined}
              search={q}
              onSearchChange={(next) => setQ(next.trim())}
              searchPlaceholder={t('intel.routing.watchSearch')}
            />
          }
          emptyTitle={t('intel.routing.watchEmpty')}
          emptyDescription={q ? t('intel.routing.watchFiltered') : t('intel.routing.watchEmptyText')}
        />
      )}
      {canWrite ? (
        <WatchDialog
          key={round}
          entry={editing === 'new' ? null : editing}
          isOpen={editing !== null}
          onOpenChange={(open) => {
            if (!open) setEditing(null);
          }}
          onSaved={reload}
        />
      ) : null}
    </div>
  );
}

function WatchDialog({
  entry,
  isOpen,
  onOpenChange,
  onSaved,
}: {
  entry: WatchlistEntry | null;
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [prefix, setPrefix] = useState(entry?.prefix ?? '');
  const [origins, setOrigins] = useState(entry ? entry.expected_origins.map((asn) => `AS${asn}`).join(', ') : '');
  const [label, setLabel] = useState(entry?.label ?? '');

  const submit = async () => {
    const expected = parseAsnList(origins);
    if (expected === null) {
      throw formProblem([{ field: 'expected_origins', message: t('work.invalidList') }], t('intel.routing.saveFailed'));
    }
    const body = { prefix: prefix.trim(), expected_origins: expected, label: label.trim() };
    if (entry) {
      await api.admin.routing.watchlist.update(entry.id, body);
      toast.ok(t('intel.routing.changed'));
    } else {
      const created = await api.admin.routing.watchlist.create(body);
      toast.ok(t('intel.routing.added', { prefix: created.data.prefix }));
    }
    onSaved();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={entry ? t('intel.routing.editTitle') : t('intel.routing.addTitle')}
      description={t('intel.routing.addText')}
      submitLabel={entry ? t('common.save') : t('intel.routing.add')}
      onSubmit={submit}
      canSubmit={prefix.trim() !== ''}
    >
      {(errors) => (
        <div className={workStyles.form}>
          <Input
            label={t('intel.routing.prefix')}
            value={prefix}
            onChange={setPrefix}
            description={t('intel.routing.prefixHint')}
            mono
            isRequired
            autoFocus
            errorMessage={errors.prefix}
            isInvalid={Boolean(errors.prefix)}
          />
          <Input
            label={t('intel.routing.origins')}
            value={origins}
            onChange={setOrigins}
            description={t('intel.routing.originsHint')}
            errorMessage={errors.expected_origins}
            isInvalid={Boolean(errors.expected_origins)}
          />
          <Input
            label={t('intel.routing.label')}
            value={label}
            onChange={setLabel}
            maxLength={200}
            errorMessage={errors.label}
            isInvalid={Boolean(errors.label)}
          />
        </div>
      )}
    </FormDialog>
  );
}

'use client';

import { Filter, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { AuditListParams, AuditLog, Envelope } from '@netpulse/api-client';
import { useListTable } from '@netpulse/api-client/react';
import {
  Button,
  CodeBlock,
  DataTable,
  DefinitionList,
  Drawer,
  FilterBar,
  Input,
  Panel,
  Tag,
  TimeAgo,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { parseTime } from '@/components/work/forms';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';

const ACTOR_TYPES = ['user', 'api_key', 'system', 'node'] as const;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const IP = /^(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9a-f:]*:[0-9a-f:.]*)$/i;

interface Narrow {
  actor: string;
  action: string;
  entity_type: string;
  entity_id: string;
  ip: string;
  from: string;
  to: string;
}

const EMPTY: Narrow = {
  actor: '',
  action: '',
  entity_type: '',
  entity_id: '',
  ip: '',
  from: '',
  to: '',
};

function actorTone(type: string): 'neutral' | 'accent' | 'info' {
  return type === 'user' ? 'neutral' : type === 'api_key' ? 'accent' : 'info';
}

/** The order of the server without ?sort=: newest entries first. */
const AUDIT_DEFAULT_SORT = { id: 'at', desc: true };

export interface AuditViewProps {
  initial: Envelope<AuditLog[]> | undefined;
}

/** The audit log with every filter of the API. A row opens its recorded details. */
export function AuditView({ initial }: AuditViewProps) {
  const t = useT();
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const [q, setQ] = useState('');
  const [narrow, setNarrow] = useState<Narrow>(EMPTY);
  const [draft, setDraft] = useState<Narrow>(EMPTY);
  const [open, setOpen] = useState(false);
  const [shown, setShown] = useState<AuditLog | null>(null);

  const params = useMemo(
    () => ({
      actor_type: filters.actor_type,
      q: q || undefined,
      actor: narrow.actor || undefined,
      action: narrow.action || undefined,
      entity_type: narrow.entity_type || undefined,
      entity_id: narrow.entity_id || undefined,
      ip: narrow.ip || undefined,
      from: parseTime(narrow.from) ?? undefined,
      to: parseTime(narrow.to) ?? undefined,
    }),
    [filters, q, narrow],
  );
  const { table } = useListTable(
    'admin/audit-logs',
    (client, request, signal) =>
      client.admin.audit(
        {
          ...params,
          cursor: request.cursor,
          limit: request.limit,
          sort: request.sort as AuditListParams['sort'],
        },
        { signal },
      ),
    { initial, params, defaultSort: AUDIT_DEFAULT_SORT },
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'actor_type',
        label: t('accounts.audit.filters.actorType'),
        options: ACTOR_TYPES.map((id) => ({ id, label: t(`accounts.audit.actorType.${id}`) })),
      },
    ],
    [t],
  );

  const errors = {
    actor: draft.actor !== '' && !UUID.test(draft.actor.trim()) ? t('work.invalidList') : undefined,
    ip: draft.ip !== '' && !IP.test(draft.ip.trim()) ? t('accounts.audit.invalidIp') : undefined,
    from: parseTime(draft.from) === undefined ? t('work.invalidTime') : undefined,
    to: parseTime(draft.to) === undefined ? t('work.invalidTime') : undefined,
  };
  const draftValid = Object.values(errors).every((error) => error === undefined);
  const active = Object.values(narrow).filter((value) => value !== '').length;

  const apply = (next: Narrow) => {
    const trimmed = Object.fromEntries(
      Object.entries(next).map(([key, value]) => [key, value.trim()]),
    ) as unknown as Narrow;
    setDraft(trimmed);
    setNarrow(trimmed);
  };

  const field = (key: keyof Narrow) => ({
    value: draft[key],
    onChange: (value: string) => setDraft((current) => ({ ...current, [key]: value })),
  });

  const columns = useMemo<DataTableColumn<AuditLog>[]>(
    () => [
      {
        id: 'at',
        sortable: true,
        header: t('accounts.audit.columns.at'),
        accessor: (row) => row.at,
        cell: (row) => <TimeAgo at={row.at} />,
        width: 150,
      },
      {
        id: 'actor',
        sortable: true,
        sortKey: 'actor_label',
        header: t('accounts.audit.columns.actor'),
        accessor: (row) => row.actor_label,
        width: 230,
      },
      {
        id: 'actor_type',
        sortable: true,
        header: t('accounts.audit.columns.actorType'),
        accessor: (row) => row.actor_type,
        cell: (row) =>
          t.dynamic(`accounts.audit.actorType.${row.actor_type}`, undefined, row.actor_type),
        width: 110,
      },
      {
        id: 'action',
        sortable: true,
        header: t('accounts.audit.columns.action'),
        accessor: (row) => row.action,
        cell: (row) => (
          <Tag size="sm" mono tone={actorTone(row.actor_type)}>
            {row.action}
          </Tag>
        ),
        width: 230,
      },
      {
        id: 'entity_type',
        sortable: true,
        header: t('accounts.audit.entityType'),
        accessor: (row) => row.entity_type,
        mono: true,
        width: 170,
      },
      {
        id: 'entity',
        sortable: true,
        sortKey: 'entity_id',
        header: t('accounts.audit.entityId'),
        accessor: (row) => row.entity_id,
        cell: (row) =>
          row.entity_id || <span className={workStyles.quiet}>{t('common.none')}</span>,
        mono: true,
        width: 300,
      },
      {
        id: 'ip',
        header: t('accounts.audit.columns.ip'),
        accessor: (row) => row.ip,
        cell: (row) => row.ip ?? <span className={workStyles.quiet}>{t('common.none')}</span>,
        mono: true,
        width: 150,
      },
    ],
    [t],
  );

  return (
    <>
      {open ? (
        <Panel>
          <form
            className={workStyles.form}
            onSubmit={(event) => {
              event.preventDefault();
              if (draftValid) apply(draft);
            }}
          >
            <div className={styles.filters}>
              <Input
                label={t('accounts.audit.action')}
                description={t('accounts.audit.actionHint')}
                mono
                {...field('action')}
              />
              <Input
                label={t('accounts.audit.entityType')}
                description={t('accounts.audit.entityTypeHint')}
                mono
                {...field('entity_type')}
              />
              <Input label={t('accounts.audit.entityId')} mono {...field('entity_id')} />
              <Input
                label={t('accounts.audit.actorId')}
                mono
                errorMessage={errors.actor}
                {...field('actor')}
              />
              <Input
                label={t('accounts.audit.ip')}
                mono
                errorMessage={errors.ip}
                {...field('ip')}
              />
              <Input
                label={t('accounts.audit.from')}
                description={t('work.timeHint')}
                mono
                errorMessage={errors.from}
                {...field('from')}
              />
              <Input
                label={t('accounts.audit.to')}
                description={t('work.timeHint')}
                mono
                errorMessage={errors.to}
                {...field('to')}
              />
            </div>
            <div className={workStyles.actions}>
              <Button type="submit" variant="primary" isDisabled={!draftValid}>
                {t('accounts.audit.apply')}
              </Button>
              <Button
                iconStart={<X />}
                onPress={() => apply(EMPTY)}
                isDisabled={active === 0 && Object.values(draft).every((value) => value === '')}
              >
                {t('accounts.audit.clear')}
              </Button>
            </div>
          </form>
        </Panel>
      ) : null}
      <DataTable
        {...table}
        aria-label={t('accounts.audit.list')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.audit"
        onRowAction={setShown}
        emptyTitle={t('accounts.audit.empty')}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={setQ}
            searchPlaceholder={t('accounts.audit.search')}
          >
            <Button
              size="sm"
              variant={active > 0 ? 'secondary' : 'ghost'}
              iconStart={<Filter />}
              onPress={() => setOpen((value) => !value)}
            >
              {active > 0 ? `${t('accounts.audit.more')} (${active})` : t('accounts.audit.more')}
            </Button>
          </FilterBar>
        }
      />
      <Drawer
        isOpen={shown !== null}
        onOpenChange={(isOpen) => (isOpen ? undefined : setShown(null))}
        title={shown?.action ?? ''}
        size="md"
        footer={
          shown ? (
            <>
              {shown.actor_id ? (
                <Button
                  onPress={() => {
                    apply({ ...EMPTY, actor: shown.actor_id ?? '' });
                    setOpen(true);
                    setShown(null);
                  }}
                >
                  {t('accounts.audit.sameActor')}
                </Button>
              ) : null}
              {shown.entity_id ? (
                <Button
                  onPress={() => {
                    apply({ ...EMPTY, entity_type: shown.entity_type, entity_id: shown.entity_id });
                    setOpen(true);
                    setShown(null);
                  }}
                >
                  {t('accounts.audit.sameEntity')}
                </Button>
              ) : null}
            </>
          ) : undefined
        }
      >
        {shown ? <AuditDetails entry={shown} /> : null}
      </Drawer>
    </>
  );
}

function AuditDetails({ entry }: { entry: AuditLog }) {
  const t = useT();
  const hasDetails = Object.keys(entry.details ?? {}).length > 0;
  return (
    <div className={styles.drawer}>
      <DefinitionList
        variant="stacked"
        items={[
          { id: 'at', term: t('accounts.audit.columns.at'), value: <TimeAgo at={entry.at} /> },
          {
            id: 'actor',
            term: t('accounts.audit.columns.actor'),
            value: `${entry.actor_label} (${t.dynamic(`accounts.audit.actorType.${entry.actor_type}`, undefined, entry.actor_type)})`,
          },
          ...(entry.actor_id
            ? [
                {
                  id: 'actorId',
                  term: t('accounts.audit.actorId'),
                  value: <span className="np-mono">{entry.actor_id}</span>,
                },
              ]
            : []),
          {
            id: 'type',
            term: t('accounts.audit.entityType'),
            value: <span className="np-mono">{entry.entity_type}</span>,
          },
          {
            id: 'entity',
            term: t('accounts.audit.entityId'),
            value: entry.entity_id ? (
              <span className="np-mono">{entry.entity_id}</span>
            ) : (
              <span className={workStyles.quiet}>{t('common.none')}</span>
            ),
          },
          {
            id: 'ip',
            term: t('accounts.audit.ip'),
            value: entry.ip ? (
              <span className="np-mono">{entry.ip}</span>
            ) : (
              <span className={workStyles.quiet}>{t('common.none')}</span>
            ),
          },
          {
            id: 'id',
            term: t('accounts.audit.entryId'),
            value: <span className="np-mono">{entry.id}</span>,
          },
        ]}
      />
      {hasDetails ? (
        <CodeBlock
          code={JSON.stringify(entry.details, null, 2)}
          language="json"
          title={t('accounts.audit.details')}
          wrap
        />
      ) : (
        <p className={workStyles.note}>{t('accounts.audit.noDetails')}</p>
      )}
    </div>
  );
}

'use client';

import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { AdminNode, Envelope, GroupListParams, NodeGroup } from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  AsnLabel,
  Button,
  CodeBlock,
  CountryLabel,
  DataTable,
  DefinitionList,
  Drawer,
  FilterBar,
  Link,
  NodeStatusText,
  Section,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import styles from '@/components/ops/ops.module.css';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { GroupForm } from './GroupForm';
import local from './groups.module.css';

export interface GroupsTabProps {
  initial: Envelope<NodeGroup[]> | undefined;
  /** Group to open at once, from ?group= in the address. */
  openId: string | null;
}

export function GroupsTab({ initial, openId }: GroupsTabProps) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('groups.write');
  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(
    () => ({ q: q || undefined, kind: filters.kind as ('static' | 'dynamic')[] | undefined }),
    [q, filters],
  );

  const { table, list } = useListTable(
    'admin/node-groups',
    (client, request, signal) =>
      client.admin.groups.list(
        { ...params, ...request, sort: request.sort as GroupListParams['sort'] },
        { signal },
      ),
    { initial, params, defaultSort: { id: 'slug', desc: false } },
  );

  const [selectedId, setSelectedId] = useState<string | null>(openId);
  const inList = list.rows.find((row) => row.id === selectedId);
  // A group from the address may not be on the first page of the list.
  const single = useQuery(
    selectedId && !inList ? `admin/node-groups/${selectedId}` : null,
    (client, signal) => client.admin.groups.get(selectedId ?? '', { signal }),
  );
  const selected = inList ?? single.data ?? null;
  const [form, setForm] = useState<{ group: NodeGroup | null; key: number } | null>(null);
  const [deleting, setDeleting] = useState<NodeGroup | null>(null);

  const columns = useMemo<DataTableColumn<NodeGroup>[]>(
    () => [
      {
        id: 'name',
        sortable: true,
        header: t('opsNodes.groups.name'),
        accessor: (row) => row.name,
        cell: (row) => <span>{row.name}</span>,
        hideable: false,
        width: 240,
      },
      {
        id: 'slug',
        sortable: true,
        header: t('opsNodes.groups.slug'),
        accessor: (row) => row.slug,
        mono: true,
        width: 180,
      },
      {
        id: 'kind',
        sortable: true,
        header: t('opsNodes.groups.kind'),
        accessor: (row) => row.kind,
        cell: (row) => (
          <Tag size="sm">
            {row.kind === 'static'
              ? t('opsNodes.groups.kinds.static')
              : t('opsNodes.groups.kinds.dynamic')}
          </Tag>
        ),
        width: 120,
      },
      {
        id: 'members',
        sortable: true,
        header: t('opsNodes.groups.members'),
        accessor: (row) => row.members,
        cell: (row) => <Value value={row.members} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'policies',
        sortable: true,
        header: t('opsNodes.groups.policies'),
        accessor: (row) => row.policies,
        cell: (row) => <Value value={row.policies} unit="integer" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'updated_at',
        sortable: true,
        header: t('opsNodes.groups.updated'),
        accessor: (row) => row.updated_at,
        cell: (row) => <TimeAgo at={row.updated_at} />,
        width: 140,
      },
    ],
    [t],
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'kind',
        label: t('opsNodes.groups.kind'),
        options: [
          { id: 'dynamic', label: t('opsNodes.groups.kinds.dynamic') },
          { id: 'static', label: t('opsNodes.groups.kinds.static') },
        ],
      },
    ],
    [t],
  );

  const filtered = q !== '' || (filters.kind?.length ?? 0) > 0;

  return (
    <>
      <DataTable
        {...table}
        aria-label={t('opsNodes.groups.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        onRowAction={(row) => setSelectedId(row.id)}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={(next) => setQ(next.trim())}
            searchPlaceholder={t('opsNodes.groups.search')}
          />
        }
        toolbarEnd={
          canWrite ? (
            <Button
              size="sm"
              variant="primary"
              iconStart={<Plus />}
              onPress={() => setForm({ group: null, key: Date.now() })}
            >
              {t('opsNodes.groups.create')}
            </Button>
          ) : null
        }
        emptyTitle={t('opsNodes.groups.emptyTitle')}
        emptyDescription={
          filtered ? t('opsNodes.groups.emptyFiltered') : t('opsNodes.groups.emptyText')
        }
      />

      <Drawer
        isOpen={selected !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setSelectedId(null);
        }}
        title={selected?.name ?? ''}
        description={selected ? <span className="np-mono">{selected.slug}</span> : undefined}
        size="lg"
        footer={
          selected && canWrite ? (
            <>
              <Button variant="ghost" iconStart={<Trash2 />} onPress={() => setDeleting(selected)}>
                {t('opsNodes.groups.delete')}
              </Button>
              <Button
                variant="primary"
                iconStart={<Pencil />}
                onPress={() => setForm({ group: selected, key: Date.now() })}
              >
                {t('opsNodes.groups.edit')}
              </Button>
            </>
          ) : undefined
        }
      >
        {selected ? <GroupDetail group={selected} /> : null}
      </Drawer>

      {form ? (
        <GroupForm
          key={form.key}
          isOpen
          onOpenChange={(isOpen) => {
            if (!isOpen) setForm(null);
          }}
          group={form.group}
          onSaved={(saved) => {
            list.reload();
            setSelectedId(saved.id);
          }}
        />
      ) : null}

      <ActionDialog
        isOpen={deleting !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setDeleting(null);
        }}
        title={t('opsNodes.groups.deleteTitle', { name: deleting?.name ?? '' })}
        description={t('opsNodes.groups.deleteText')}
        confirmLabel={t('common.delete')}
        tone="danger"
        onConfirm={async () => {
          if (!deleting) return;
          await api.admin.groups.remove(deleting.id);
          setSelectedId(null);
          list.reload();
        }}
        successMessage={t('opsNodes.groups.deleted')}
      />
    </>
  );
}

function GroupDetail({ group }: { group: NodeGroup }) {
  const t = useT();
  const { table } = useListTable(
    `admin/node-groups/${group.id}/members?u=${group.updated_at}`,
    (client, request, signal) => client.admin.groups.members(group.id, request, { signal }),
  );
  const columns = useMemo<DataTableColumn<AdminNode>[]>(
    () => [
      {
        id: 'status',
        header: t('opsNodes.anchors.status'),
        accessor: (row) => row.status,
        cell: (row) => <NodeStatusText status={row.status} size="sm" />,
        width: 130,
      },
      {
        id: 'name',
        header: t('opsNodes.registrations.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.id)}`} variant="quiet" mono>
            {row.name}
          </Link>
        ),
        width: 220,
      },
      {
        id: 'country',
        header: t('opsNodes.anchors.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 150,
      },
      {
        id: 'asn',
        header: t('opsNodes.anchors.network'),
        accessor: (row) => row.asn,
        cell: (row) => <AsnLabel asn={row.asn} />,
        width: 110,
      },
    ],
    [t],
  );

  return (
    <div className={local.drawerBody}>
      <DefinitionList
        variant="stacked"
        items={[
          {
            id: 'description',
            term: t('opsNodes.groups.description'),
            value: group.description || (
              <span className={styles.quiet}>{t('opsNodes.groups.noDescription')}</span>
            ),
          },
          {
            id: 'kind',
            term: t('opsNodes.groups.kind'),
            value: `${t(`opsNodes.groups.kinds.${group.kind === 'static' ? 'static' : 'dynamic'}`)}. ${t(
              `opsNodes.groups.kindHints.${group.kind === 'static' ? 'static' : 'dynamic'}`,
            )}`,
          },
          {
            id: 'members',
            term: t('opsNodes.groups.members'),
            value: <Value value={group.members} unit="integer" />,
          },
          {
            id: 'policies',
            term: t('opsNodes.groups.policies'),
            value: <Value value={group.policies} unit="integer" />,
          },
          {
            id: 'updated',
            term: t('opsNodes.groups.updated'),
            value: <TimeAgo at={group.updated_at} />,
          },
        ]}
      />
      {group.kind === 'dynamic' ? (
        <Section title={t('opsNodes.groups.rules')} level={3}>
          <CodeBlock code={JSON.stringify(group.rules, null, 2)} language="json" />
        </Section>
      ) : null}
      <Section title={t('opsNodes.groups.memberList')} level={3}>
        <DataTable
          {...table}
          aria-label={t('opsNodes.groups.memberLabel')}
          columns={columns}
          getRowId={(row) => row.id}
          hideToolbar
          emptyTitle={t('opsNodes.groups.noMembers')}
        />
      </Section>
    </div>
  );
}

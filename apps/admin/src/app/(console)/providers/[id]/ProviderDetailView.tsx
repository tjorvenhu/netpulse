'use client';

import { List, Pencil, Trash2 } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import type { Entity, EntityListParams, Envelope, Provider } from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  AsnLabel,
  Button,
  CountryLabel,
  DataTable,
  DefinitionList,
  Link,
  NoData,
  PageHeader,
  Panel,
  Section,
  TimeAgo,
  Value,
  type DataTableColumn,
  type DefinitionItem,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import local from '../../targets/_parts/targets.module.css';
import { isProviderKind, ProviderFormDialog, STATUS_API_KINDS } from '../ProviderForm';

function urlValue(url: string) {
  return url ? (
    <Link href={url} mono>
      {url}
    </Link>
  ) : (
    <NoData />
  );
}

export function ProviderDetailView({ initial }: { initial: Envelope<Provider> }) {
  const t = useT();
  const router = useRouter();
  const api = useApiClient();
  const canWrite = useCan('targets.write');
  const id = initial.data.id;

  const query = useQuery(
    `admin/providers/${id}`,
    (client, signal) => client.admin.providers.get(id, { signal }),
    {
      fallbackData: initial,
    },
  );
  const provider = query.data ?? initial.data;

  const entities = useListTable(
    `admin/entities?provider=${id}`,
    (client, request, signal) =>
      client.admin.entities(
        {
          provider: id,
          cursor: request.cursor ?? undefined,
          limit: request.limit,
          sort: request.sort as EntityListParams['sort'],
        },
        { signal },
      ),
    { defaultSort: { id: 'name', desc: false } },
  );

  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const apiKind = (STATUS_API_KINDS as readonly string[]).includes(provider.status_api_kind)
    ? t(
        `opsTargets.providers.apiKind.${provider.status_api_kind as (typeof STATUS_API_KINDS)[number]}`,
      )
    : null;

  const items: DefinitionItem[] = [
    {
      id: 'slug',
      term: t('opsTargets.providers.slug'),
      value: <span className={local.mono}>{provider.slug}</span>,
    },
    {
      id: 'kind',
      term: t('opsTargets.providers.kindLabel'),
      value: isProviderKind(provider.kind)
        ? t(`opsTargets.providers.kind.${provider.kind}`)
        : provider.kind,
    },
    {
      id: 'country',
      term: t('opsTargets.providers.country'),
      value: <CountryLabel code={provider.country} showName />,
    },
    { id: 'website', term: t('opsTargets.providers.website'), value: urlValue(provider.website) },
    {
      id: 'statusPage',
      term: t('opsTargets.providers.statusPage'),
      value: urlValue(provider.status_page_url),
    },
    {
      id: 'statusApi',
      term: t('opsTargets.providers.statusApi'),
      value: provider.status_api_url ? (
        <span className={local.list}>
          {urlValue(provider.status_api_url)}
          {apiKind ? <span className={local.quiet}>{apiKind}</span> : null}
        </span>
      ) : (
        <NoData />
      ),
    },
    {
      id: 'source',
      term: t('opsTargets.providers.source'),
      value: <span className={local.mono}>{provider.source}</span>,
    },
    {
      id: 'targets',
      term: t('opsTargets.providers.targets'),
      value: <Value value={provider.targets} unit="integer" />,
    },
    {
      id: 'created',
      term: t('opsTargets.providers.createdAt'),
      value: <TimeAgo at={provider.created_at} />,
    },
    {
      id: 'updated',
      term: t('opsTargets.providers.updatedAt'),
      value: <TimeAgo at={provider.updated_at} />,
    },
  ];

  const columns = useMemo<DataTableColumn<Entity>[]>(
    () => [
      {
        id: 'name',
        sortable: true,
        header: t('opsTargets.providers.entityColumns.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 260,
      },
      {
        id: 'kind',
        sortable: true,
        header: t('opsTargets.providers.entityColumns.kind'),
        accessor: (row) => row.kind,
        mono: true,
        width: 150,
      },
      {
        id: 'country',
        sortable: true,
        header: t('opsTargets.providers.entityColumns.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 120,
      },
      {
        id: 'city',
        header: t('opsTargets.providers.entityColumns.city'),
        accessor: (row) => row.city || null,
        width: 160,
      },
      {
        id: 'asn',
        sortable: true,
        header: t('opsTargets.providers.entityColumns.asn'),
        accessor: (row) => row.asn,
        cell: (row) => <AsnLabel asn={row.asn} />,
        width: 120,
      },
      {
        id: 'targets',
        sortable: true,
        header: t('opsTargets.providers.entityColumns.targets'),
        accessor: (row) => row.targets,
        cell: (row) => <Value value={row.targets} unit="integer" />,
        align: 'end',
        width: 90,
      },
      {
        id: 'active',
        sortable: true,
        header: t('opsTargets.providers.entityColumns.active'),
        accessor: (row) => (row.active ? t('opsTargets.yes') : t('opsTargets.no')),
        width: 90,
      },
    ],
    [t],
  );

  return (
    <>
      <PageHeader
        title={provider.name}
        demo={query.meta?.demo}
        actions={
          <>
            {provider.targets > 0 ? (
              <Button
                iconStart={<List />}
                href={`/targets?provider=${encodeURIComponent(provider.id)}`}
              >
                {t('opsTargets.providers.showTargets')}
              </Button>
            ) : null}
            {canWrite ? (
              <>
                <Button iconStart={<Pencil />} onPress={() => setEditing(true)}>
                  {t('opsTargets.providers.edit')}
                </Button>
                {provider.targets === 0 ? (
                  <Button variant="danger" iconStart={<Trash2 />} onPress={() => setDeleting(true)}>
                    {t('opsTargets.providers.delete')}
                  </Button>
                ) : null}
              </>
            ) : null}
          </>
        }
      />
      <Panel title={t('opsTargets.providers.sectionProvider')} level={2}>
        <DefinitionList items={items} />
        {canWrite && provider.targets > 0 ? (
          <p className={local.quiet}>
            {t('opsTargets.providers.deleteBlocked', { count: provider.targets })}
          </p>
        ) : null}
      </Panel>
      <Section
        title={t('opsTargets.providers.entities')}
        description={t('opsTargets.providers.entitiesText')}
      >
        <DataTable
          {...entities.table}
          aria-label={t('opsTargets.providers.entitiesLabel')}
          columns={columns}
          getRowId={(row) => row.id}
          storageKey="admin.provider.entities"
          hideToolbar
          emptyTitle={t('opsTargets.providers.entitiesEmpty')}
          emptyDescription={t('opsTargets.providers.entitiesEmptyText')}
        />
      </Section>
      {canWrite ? (
        <>
          <ProviderFormDialog
            isOpen={editing}
            onOpenChange={setEditing}
            provider={provider}
            onSaved={(next) => query.write({ ...(query.envelope ?? initial), data: next })}
          />
          <ActionDialog
            isOpen={deleting}
            onOpenChange={setDeleting}
            title={t('opsTargets.providers.deleteTitle', { name: provider.name })}
            description={t('opsTargets.providers.deleteText')}
            confirmLabel={t('opsTargets.providers.delete')}
            tone="danger"
            successMessage={t('opsTargets.providers.deleted', { name: provider.name })}
            onConfirm={async () => {
              await api.admin.providers.remove(id);
              router.push('/providers');
              router.refresh();
            }}
          />
        </>
      ) : null}
    </>
  );
}

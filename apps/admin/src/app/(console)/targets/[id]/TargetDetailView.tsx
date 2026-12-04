'use client';

import { Check, Ellipsis, Pencil, ShieldCheck } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import {
  toApiError,
  type AdminTarget,
  type Envelope,
  type TargetHistoryEntry,
  type TargetNode,
} from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Button,
  Combobox,
  CountryLabel,
  DataTable,
  DefinitionList,
  Freshness,
  Link,
  Menu,
  NodeStatusText,
  NoData,
  PageHeader,
  Panel,
  Tabs,
  Tag,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type DefinitionItem,
  type MenuEntry,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import {
  REVIEW_ACTIONS,
  REVIEW_FROM,
  TargetStatusTag,
  useBasisLabel,
  ValidationTag,
  type ReviewAction,
} from '../_parts/labels';
import { ReviewDialog, type ReviewRequest } from '../_parts/ReviewDialog';
import { TargetFormDialog } from '../_parts/TargetForm';
import local from '../_parts/targets.module.css';
import type { TargetNodeListParams } from '@netpulse/api-client';

type TabId = 'nodes' | 'history';

function describeDetails(details: Record<string, unknown>): string {
  return Object.entries(details)
    .map(([key, value]) => {
      if (value && typeof value === 'object' && 'from' in value && 'to' in value) {
        const change = value as { from: unknown; to: unknown };
        return `${key}: ${JSON.stringify(change.from)} → ${JSON.stringify(change.to)}`;
      }
      return `${key}: ${JSON.stringify(value)}`;
    })
    .join('; ');
}

export function TargetDetailView({ initial }: { initial: Envelope<AdminTarget> }) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const api = useApiClient();
  const canWrite = useCan('targets.write');
  const canReview = useCan('targets.review');
  const basisLabel = useBasisLabel();
  const id = initial.data.id;

  const query = useQuery(
    `admin/targets/${id}`,
    (client, signal) => client.admin.targets.get(id, { signal }),
    {
      fallbackData: initial,
    },
  );
  const target = query.data ?? initial.data;

  const nodes = useListTable(
    `admin/targets/${id}/nodes`,
    (client, request, signal) =>
      client.admin.targets.nodes(
        id,
        {
          cursor: request.cursor ?? undefined,
          limit: request.limit,
          sort: request.sort as TargetNodeListParams['sort'],
        },
        { signal },
      ),
    { defaultSort: { id: 'node', desc: false } },
  );
  const history = useListTable(`admin/targets/${id}/history`, (client, request, signal) =>
    client.admin.targets.history(
      id,
      { cursor: request.cursor ?? undefined, limit: request.limit },
      { signal },
    ),
  );

  const refresh = (next?: AdminTarget) => {
    if (next) query.write({ ...(query.envelope ?? initial), data: next });
    else void query.reload();
    history.list.reload();
    nodes.list.reload();
  };

  // Dialogs.

  const [editing, setEditing] = useState(false);
  const [review, setReview] = useState<ReviewRequest | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [merging, setMerging] = useState(false);
  const toast = useToast();
  const [validating, setValidating] = useState(false);

  const reviewActions = canReview
    ? REVIEW_ACTIONS.filter((action) => REVIEW_FROM[action].includes(target.status))
    : [];
  const menuActions = reviewActions.filter((action) => action !== 'approve');

  const validate = async () => {
    setValidating(true);
    try {
      const { data } = await api.admin.targets.validate(id);
      const title = t('opsTargets.detail.validated', {
        status: t.dynamic(`opsTargets.validation.${data.status}`, undefined, data.status),
      });
      if (data.status === 'ok') toast.ok(title, data.detail || undefined);
      else toast.show({ tone: 'warn', title, description: data.detail || undefined });
      refresh();
    } catch (cause) {
      toast.error(t('ops.kit.failed'), toApiError(cause).problem.detail);
    } finally {
      setValidating(false);
    }
  };

  const more: MenuEntry[] = [
    ...menuActions.map((action) => ({
      id: action,
      label: t(`opsTargets.review.${action}`),
      danger: action !== 'reject',
    })),
    ...(canWrite
      ? [
          ...(menuActions.length > 0 ? [{ type: 'separator' as const, id: 'separator' }] : []),
          { id: 'merge', label: t('opsTargets.detail.merge') },
          { id: 'delete', label: t('opsTargets.detail.delete'), danger: true },
        ]
      : []),
  ];

  const onMenu = (key: string) => {
    if (key === 'merge') setMerging(true);
    else if (key === 'delete') setDeleting(true);
    else setReview({ target, action: key as ReviewAction });
  };

  // Facts.

  const yesNo = (value: boolean) => (value ? t('opsTargets.yes') : t('opsTargets.no'));
  const text = (value: string) => (value === '' ? <NoData /> : value);

  const stateItems: DefinitionItem[] = [
    {
      id: 'status',
      term: t('opsTargets.detail.status'),
      value: <TargetStatusTag status={target.status} />,
    },
    { id: 'enabled', term: t('opsTargets.detail.enabled'), value: yesNo(target.enabled) },
    { id: 'basis', term: t('opsTargets.detail.basis'), value: basisLabel(target.approval_basis) },
    { id: 'note', term: t('opsTargets.detail.basisNote'), value: text(target.approval_note) },
    {
      id: 'validation',
      term: t('opsTargets.detail.validation'),
      value: <ValidationTag status={target.validation_status} />,
    },
    {
      id: 'validated',
      term: t('opsTargets.detail.validatedAt'),
      value: <TimeAgo at={target.last_validated_at} />,
    },
    ...(target.validation_detail
      ? [
          {
            id: 'validationDetail',
            term: t('opsTargets.detail.validationDetail'),
            value: target.validation_detail,
          },
        ]
      : []),
    {
      id: 'created',
      term: t('opsTargets.detail.created'),
      value: <TimeAgo at={target.created_at} />,
    },
    {
      id: 'updated',
      term: t('opsTargets.detail.updated'),
      value: <TimeAgo at={target.updated_at} />,
    },
  ];

  const targetItems: DefinitionItem[] = [
    {
      id: 'host',
      term: t('opsTargets.detail.host'),
      value: <span className={`${local.mono} ${local.wrap}`}>{target.host}</span>,
    },
    {
      id: 'slug',
      term: t('opsTargets.detail.slug'),
      value: <span className={local.mono}>{target.slug}</span>,
    },
    {
      id: 'category',
      term: t('opsTargets.detail.category'),
      value: t(`state.targetCategory.${target.category}`),
    },
    {
      id: 'provider',
      term: t('opsTargets.detail.provider'),
      value: target.provider ? (
        <Link href={`/providers/${encodeURIComponent(target.provider.id)}`}>
          {target.provider.name}
        </Link>
      ) : (
        <NoData />
      ),
    },
    {
      id: 'entity',
      term: t('opsTargets.detail.entity'),
      value: target.entity ? target.entity.name : <NoData />,
    },
    {
      id: 'source',
      term: t('opsTargets.detail.source'),
      value: target.source ? <Link href={`/discovery`}>{target.source.name}</Link> : <NoData />,
    },
    {
      id: 'sourceUrl',
      term: t('opsTargets.detail.sourceUrl'),
      value: target.source_url ? (
        <Link href={target.source_url} mono>
          {target.source_url}
        </Link>
      ) : (
        <NoData />
      ),
    },
    { id: 'asn', term: t('opsTargets.detail.asn'), value: <AsnLabel asn={target.asn} /> },
    {
      id: 'country',
      term: t('opsTargets.detail.country'),
      value: <CountryLabel code={target.country} showName />,
    },
    { id: 'city', term: t('opsTargets.detail.city'), value: text(target.city) },
    {
      id: 'position',
      term: t('opsTargets.detail.position'),
      value:
        target.latitude === null || target.longitude === null ? (
          <NoData />
        ) : (
          <span className={local.mono}>
            {fmt.decimal(target.latitude, 3)}, {fmt.decimal(target.longitude, 3)}
          </span>
        ),
    },
    {
      id: 'scope',
      term: t('opsTargets.detail.scope'),
      value: t(`opsTargets.scope.${target.scope}`),
    },
    { id: 'anycast', term: t('opsTargets.detail.anycast'), value: yesNo(target.anycast) },
    { id: 'anchor', term: t('opsTargets.detail.anchor'), value: yesNo(target.is_anchor) },
    {
      id: 'tags',
      term: t('opsTargets.detail.tags'),
      value:
        target.tags.length === 0 ? (
          <span className={local.quiet}>{t('common.none')}</span>
        ) : (
          <span className={local.list}>
            {target.tags.map((tag) => (
              <Tag key={tag} size="sm" mono>
                {tag}
              </Tag>
            ))}
          </span>
        ),
    },
  ];

  const ipVersion = target.ip_version === 4 ? 'v4' : target.ip_version === 6 ? 'v6' : 'any';
  const limitItems: DefinitionItem[] = [
    {
      id: 'ipVersion',
      term: t('opsTargets.detail.ipVersion'),
      value: t(`opsTargets.ipVersion.${ipVersion}`),
    },
    {
      id: 'protocols',
      term: t('opsTargets.detail.protocols'),
      value: (
        <span className={local.list}>
          {target.protocols.map((type) => (
            <Tag key={type} size="sm">
              {t(`opsTargets.type.${type}`)}
            </Tag>
          ))}
        </span>
      ),
    },
    {
      id: 'ports',
      term: t('opsTargets.detail.ports'),
      value:
        target.ports.length === 0 ? (
          <span className={local.quiet}>{t('common.none')}</span>
        ) : (
          <span className={local.mono}>{target.ports.join(', ')}</span>
        ),
    },
    {
      id: 'priority',
      term: t('opsTargets.detail.priority'),
      value: <Value value={target.priority} unit="integer" />,
    },
    {
      id: 'maxRequests',
      term: t('opsTargets.detail.maxRequests'),
      value: <Value value={target.max_requests_per_min} unit="integer" />,
    },
    {
      id: 'nodesRange',
      term: t('opsTargets.detail.nodesRange'),
      value: t('opsTargets.detail.nodesRangeValue', {
        min: fmt.integer(target.min_nodes),
        max: fmt.integer(target.max_nodes),
      }),
    },
  ];

  const liveItems: DefinitionItem[] = [
    {
      id: 'assigned',
      term: t('opsTargets.detail.nodesAssigned'),
      value: <Value value={target.live.nodes_assigned} unit="integer" />,
    },
    {
      id: 'requests',
      term: t('opsTargets.detail.requestsPerMin'),
      value: <Value value={target.live.requests_per_min} unit="integer" />,
    },
    {
      id: 'success',
      term: t('opsTargets.detail.success'),
      value: <Value value={target.live.success_rate_1h} unit="ratio" />,
    },
    {
      id: 'latency',
      term: t('opsTargets.detail.latency'),
      value: <Value value={target.live.median_latency_ms} unit="ms" />,
    },
  ];

  // Tables.

  const nodeColumns = useMemo<DataTableColumn<TargetNode>[]>(
    () => [
      {
        id: 'node',
        sortable: true,
        header: t('opsTargets.detail.nodeColumns.node'),
        accessor: (row) => row.node.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.node.id)}`} variant="quiet" mono>
            {row.node.name}
          </Link>
        ),
        hideable: false,
        width: 210,
      },
      {
        id: 'status',
        sortable: true,
        header: t('opsTargets.detail.nodeColumns.status'),
        accessor: (row) => row.status,
        cell: (row) => (
          <NodeStatusText
            status={row.status as Parameters<typeof NodeStatusText>[0]['status']}
            size="sm"
          />
        ),
        width: 140,
      },
      {
        id: 'country',
        sortable: true,
        header: t('opsTargets.detail.nodeColumns.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 110,
      },
      {
        id: 'asn',
        sortable: true,
        header: t('opsTargets.detail.nodeColumns.asn'),
        accessor: (row) => row.asn,
        cell: (row) => <AsnLabel asn={row.asn} />,
        width: 120,
      },
      {
        id: 'networkType',
        sortable: true,
        sortKey: 'network_type',
        header: t('opsTargets.detail.nodeColumns.networkType'),
        accessor: (row) => row.network_type,
        mono: true,
        width: 80,
      },
      {
        id: 'plan',
        sortable: true,
        header: t('opsTargets.detail.nodeColumns.plan'),
        accessor: (row) => row.plan.name,
        cell: (row) => (
          <Link href={`/plans/${encodeURIComponent(row.plan.id)}`} variant="quiet">
            {row.plan.name}
          </Link>
        ),
        width: 200,
      },
      {
        id: 'type',
        sortable: true,
        header: t('opsTargets.detail.nodeColumns.type'),
        accessor: (row) =>
          t.dynamic(`opsTargets.type.${row.measurement_type}`, undefined, row.measurement_type),
        width: 120,
      },
      {
        id: 'ipVersion',
        header: t('opsTargets.detail.nodeColumns.ipVersion'),
        accessor: (row) => `IPv${row.ip_version}`,
        mono: true,
        width: 80,
      },
      {
        id: 'interval',
        sortable: true,
        sortKey: 'interval_sec',
        header: t('opsTargets.detail.nodeColumns.interval'),
        accessor: (row) => row.interval_sec,
        cell: (row) => <Value value={row.interval_sec} unit="duration" />,
        align: 'end',
        width: 100,
      },
      {
        id: 'bucket',
        header: t('opsTargets.detail.nodeColumns.bucket'),
        accessor: (row) => row.bucket,
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'distance',
        sortable: true,
        sortKey: 'distance_km',
        header: t('opsTargets.detail.nodeColumns.distance'),
        accessor: (row) => row.distance_km,
        cell: (row) =>
          row.distance_km === null ? (
            <NoData />
          ) : (
            t('opsTargets.detail.kmValue', { km: fmt.integer(row.distance_km) })
          ),
        align: 'end',
        width: 110,
      },
      {
        id: 'score',
        sortable: true,
        header: t('opsTargets.detail.nodeColumns.score'),
        accessor: (row) => row.score,
        cell: (row) => <Value value={row.score} unit="decimal" />,
        align: 'end',
        width: 90,
      },
    ],
    [t, fmt],
  );

  const historyColumns = useMemo<DataTableColumn<TargetHistoryEntry>[]>(
    () => [
      {
        id: 'at',
        header: t('opsTargets.detail.historyColumns.at'),
        accessor: (row) => row.at,
        cell: (row) => <TimeAgo at={row.at} />,
        width: 150,
      },
      {
        id: 'action',
        header: t('opsTargets.detail.historyColumns.action'),
        accessor: (row) => row.action,
        cell: (row) =>
          t.dynamic(`opsTargets.detail.historyAction.${row.action}`, undefined, row.action),
        width: 140,
      },
      {
        id: 'actor',
        header: t('opsTargets.detail.historyColumns.actor'),
        accessor: (row) => row.actor?.label ?? t('opsTargets.detail.system'),
        width: 170,
      },
      {
        id: 'note',
        header: t('opsTargets.detail.historyColumns.note'),
        accessor: (row) => row.note || null,
        width: 320,
      },
      {
        id: 'details',
        header: t('opsTargets.detail.historyColumns.details'),
        accessor: (row) => describeDetails(row.details) || null,
        mono: true,
        width: 360,
      },
    ],
    [t],
  );

  const name = target.name;

  return (
    <>
      <PageHeader
        title={name}
        description={
          <span className={local.list}>
            <TargetStatusTag status={target.status} />
            <span className={local.mono}>{target.host}</span>
          </span>
        }
        demo={query.meta?.demo}
        meta={<Freshness freshness={query.meta?.freshness} />}
        actions={
          <>
            {reviewActions.includes('approve') ? (
              <Button
                variant="primary"
                iconStart={<Check />}
                onPress={() => setReview({ target, action: 'approve' })}
              >
                {t('opsTargets.review.approve')}
              </Button>
            ) : null}
            {canWrite ? (
              <>
                <Button iconStart={<Pencil />} onPress={() => setEditing(true)}>
                  {t('opsTargets.detail.edit')}
                </Button>
                <Button
                  iconStart={<ShieldCheck />}
                  loading={validating}
                  onPress={() => void validate()}
                >
                  {t('opsTargets.detail.validate')}
                </Button>
              </>
            ) : null}
            {more.length > 0 ? (
              <Menu
                aria-label={t('opsTargets.detail.more')}
                trigger={
                  <Button variant="ghost" iconStart={<Ellipsis />}>
                    {t('opsTargets.detail.more')}
                  </Button>
                }
                items={more}
                onAction={onMenu}
              />
            ) : null}
          </>
        }
      />

      <div className={local.columns}>
        <Panel title={t('opsTargets.detail.sectionState')} level={2}>
          <DefinitionList items={stateItems} />
        </Panel>
        <Panel title={t('opsTargets.detail.sectionTarget')} level={2}>
          <DefinitionList items={targetItems} />
        </Panel>
        <Panel title={t('opsTargets.detail.sectionLimits')} level={2}>
          <DefinitionList items={limitItems} />
        </Panel>
        <Panel title={t('opsTargets.detail.sectionLive')} level={2} demo={query.meta?.demo}>
          <DefinitionList items={liveItems} />
        </Panel>
      </div>

      <Tabs<TabId>
        aria-label={t('opsTargets.detail.tabs')}
        items={[
          {
            id: 'nodes',
            label: t('opsTargets.detail.tabNodes'),
            ...(nodes.table.totalRows !== null ? { count: nodes.table.totalRows } : {}),
          },
          { id: 'history', label: t('opsTargets.detail.tabHistory') },
        ]}
      >
        {(tab) =>
          tab === 'nodes' ? (
            <DataTable
              {...nodes.table}
              aria-label={t('opsTargets.detail.nodesLabel')}
              columns={nodeColumns}
              getRowId={(row) => row.assignment_id}
              storageKey="admin.target.nodes"
              emptyTitle={t('opsTargets.detail.nodesEmpty')}
              emptyDescription={t('opsTargets.detail.nodesEmptyText')}
            />
          ) : (
            <DataTable
              {...history.table}
              aria-label={t('opsTargets.detail.historyLabel')}
              columns={historyColumns}
              getRowId={(row) => row.id}
              storageKey="admin.target.history"
              emptyTitle={t('opsTargets.detail.historyEmpty')}
            />
          )
        }
      </Tabs>

      {canWrite ? (
        <TargetFormDialog
          isOpen={editing}
          onOpenChange={setEditing}
          target={target}
          onSaved={(next) => refresh(next)}
        />
      ) : null}
      <ReviewDialog
        request={review}
        onClose={() => setReview(null)}
        onDone={(next) => {
          setReview(null);
          refresh(next);
        }}
      />
      {canWrite ? (
        <>
          <ActionDialog
            isOpen={deleting}
            onOpenChange={setDeleting}
            title={t('opsTargets.detail.deleteTitle', { name })}
            description={t('opsTargets.detail.deleteText')}
            confirmLabel={t('opsTargets.detail.delete')}
            tone="danger"
            successMessage={t('opsTargets.detail.deleted', { name })}
            onConfirm={async () => {
              await api.admin.targets.remove(id);
              router.push('/targets');
              router.refresh();
            }}
          />
          <MergeDialog
            isOpen={merging}
            onOpenChange={setMerging}
            target={target}
            onMerged={(survivor) => router.push(`/targets/${encodeURIComponent(survivor.id)}`)}
          />
        </>
      ) : null}
    </>
  );
}

function MergeDialog({
  isOpen,
  onOpenChange,
  target,
  onMerged,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  target: AdminTarget;
  onMerged: (survivor: AdminTarget) => void;
}) {
  const t = useT();
  const api = useApiClient();
  const [survivor, setSurvivor] = useState<string | null>(null);
  const [errors, setErrors] = useState<FieldErrors>({});

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={(open) => {
        if (!open) setSurvivor(null);
        onOpenChange(open);
      }}
      title={t('opsTargets.detail.mergeTitle', { name: target.name })}
      description={t('opsTargets.detail.mergeText', { name: target.name })}
      submitLabel={t('opsTargets.detail.mergeSubmit')}
      size="md"
      onFieldErrors={setErrors}
      successMessage={t('opsTargets.detail.merged', { name: target.name })}
      onSubmit={async () => {
        if (!survivor) throw new FormCheck({ target_id: t('opsTargets.detail.mergePick') });
        const envelope = await api.admin.targets.merge({
          source_id: target.id,
          target_id: survivor,
        });
        onMerged(envelope.data);
      }}
    >
      <Combobox
        label={t('opsTargets.detail.mergeInto')}
        placeholder={t('opsTargets.detail.mergeSearch')}
        selectedKey={survivor}
        onSelectionChange={setSurvivor}
        loadItems={async (text, signal) => {
          const envelope = await api.admin.targets.list(
            { q: text.trim() || undefined, limit: 20 },
            { signal },
          );
          return envelope.data
            .filter((entry) => entry.id !== target.id)
            .map((entry) => ({ id: entry.id, label: entry.name, description: entry.host }));
        }}
        errorMessage={errors.target_id ?? errors.source_id}
        isRequired
        fullWidth
      />
    </FormDialog>
  );
}

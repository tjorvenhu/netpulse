'use client';

import { Eraser, Pencil, Plus, Trash2 } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';

import type {
  BlocklistEffect,
  BlocklistEntry,
  BlocklistListParams,
  Envelope,
} from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  DataTable,
  FilterBar,
  Freshness,
  IconButton,
  Input,
  PageHeader,
  Select,
  Tag,
  Textarea,
  TimeAgo,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { useEraseMeasurements } from '@/components/accounts/useEraseMeasurements';
import { ActionDialog } from '@/components/ops/ActionDialog';
import { FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { fromLocalInput, toLocalInput } from '@/components/ops/form';
import styles from '@/components/ops/ops.module.css';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import local from '../targets/_parts/targets.module.css';
import { useOnChange } from '@/components/ops/useOnChange';

const KINDS = ['cidr', 'hostname', 'domain_suffix', 'asn'] as const;
const ORIGINS = ['admin', 'opt_out', 'abuse_report'] as const;
const ALL_ORIGINS = [...ORIGINS, 'system'] as const;

type Kind = (typeof KINDS)[number];

function isKind(value: string): value is Kind {
  return (KINDS as readonly string[]).includes(value);
}

export function BlocklistView({ initial }: { initial: Envelope<BlocklistEntry[]> }) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('blocklist.write');

  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo<BlocklistListParams>(() => {
    const state = filters.state?.[0];
    return {
      q: q === '' ? undefined : q,
      kind: filters.kind as BlocklistListParams['kind'],
      origin: filters.origin as BlocklistListParams['origin'],
      in_force: state === 'true' ? true : state === 'false' ? false : undefined,
    };
  }, [q, filters]);

  const { table, list } = useListTable(
    'admin/blocklist',
    (client, request, signal) =>
      client.admin.blocklist.list(
        {
          ...params,
          cursor: request.cursor ?? undefined,
          limit: request.limit,
          sort: request.sort as BlocklistListParams['sort'],
        },
        { signal },
      ),
    { initial, params, defaultSort: { id: 'created_at', desc: true } },
  );

  const kindLabel = useCallback(
    (kind: string) => (isKind(kind) ? t(`opsTargets.blocklist.kind.${kind}`) : kind),
    [t],
  );
  const originLabel = useCallback(
    (origin: string) =>
      (ALL_ORIGINS as readonly string[]).includes(origin)
        ? t(`opsTargets.blocklist.originName.${origin as (typeof ALL_ORIGINS)[number]}`)
        : origin,
    [t],
  );

  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<BlocklistEntry | null>(null);
  const [removing, setRemoving] = useState<BlocklistEntry | null>(null);
  const [effect, setEffect] = useState<{ value: string; effect: BlocklistEffect } | null>(null);
  const erase = useEraseMeasurements();

  const columns = useMemo<DataTableColumn<BlocklistEntry>[]>(() => {
    const out: DataTableColumn<BlocklistEntry>[] = [
      {
        id: 'value',
        sortable: true,
        header: t('opsTargets.blocklist.value'),
        accessor: (row) => row.value,
        mono: true,
        hideable: false,
        width: 230,
      },
      {
        id: 'kind',
        sortable: true,
        header: t('opsTargets.blocklist.kindLabel'),
        accessor: (row) => kindLabel(row.kind),
        width: 130,
      },
      {
        id: 'origin',
        sortable: true,
        header: t('opsTargets.blocklist.origin'),
        accessor: (row) => originLabel(row.origin),
        width: 140,
      },
      {
        id: 'state',
        header: t('opsTargets.blocklist.state'),
        accessor: (row) => row.in_force,
        cell: (row) => (
          <Tag size="sm" tone={row.in_force ? 'warn' : 'neutral'}>
            {row.in_force ? t('opsTargets.blocklist.inForce') : t('opsTargets.blocklist.expired')}
          </Tag>
        ),
        width: 120,
      },
      {
        id: 'reason',
        header: t('opsTargets.blocklist.reason'),
        accessor: (row) => row.reason,
        width: 340,
      },
      {
        id: 'requested_by',
        header: t('opsTargets.blocklist.requestedBy'),
        accessor: (row) => row.requested_by || null,
        width: 200,
      },
      {
        id: 'expires_at',
        sortable: true,
        header: t('opsTargets.blocklist.expiresAt'),
        accessor: (row) => row.expires_at,
        cell: (row) =>
          row.expires_at === null ? (
            <span className={local.quiet}>{t('opsTargets.blocklist.noExpiry')}</span>
          ) : (
            <TimeAgo at={row.expires_at} />
          ),
        width: 140,
      },
      {
        id: 'created_at',
        sortable: true,
        header: t('opsTargets.blocklist.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
      },
    ];
    if (canWrite) {
      out.push({
        id: 'actions',
        header: '',
        hideable: false,
        resizable: false,
        width: 136,
        cell: (row) => {
          const eraseButton = (
            <IconButton
              size="sm"
              label={t('dataRights.erase.action')}
              onPress={() =>
                void erase({
                  title: t('dataRights.erase.blocklistTitle', { value: row.value }),
                  description: t('dataRights.erase.blocklistText'),
                  call: () => api.admin.dataRights.eraseBlocklisted(row.id),
                })
              }
            >
              <Eraser />
            </IconButton>
          );
          return row.origin === 'system' ? (
            <span className={local.rowActions}>
              <span className={local.quiet} title={t('opsTargets.blocklist.systemHint')}>
                {t('opsTargets.blocklist.originName.system')}
              </span>
              {eraseButton}
            </span>
          ) : (
            <span
              className={local.rowActions}
              aria-label={t('opsTargets.blocklist.rowActions', { value: row.value })}
            >
              <IconButton
                size="sm"
                label={t('opsTargets.blocklist.edit')}
                onPress={() => setEditing(row)}
              >
                <Pencil />
              </IconButton>
              <IconButton
                size="sm"
                label={t('opsTargets.blocklist.remove')}
                onPress={() => setRemoving(row)}
              >
                <Trash2 />
              </IconButton>
              {eraseButton}
            </span>
          );
        },
      });
    }
    return out;
  }, [t, api, erase, canWrite, kindLabel, originLabel]);

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'kind',
        label: t('opsTargets.blocklist.filters.kind'),
        options: KINDS.map((kind) => ({ id: kind, label: t(`opsTargets.blocklist.kind.${kind}`) })),
      },
      {
        id: 'origin',
        label: t('opsTargets.blocklist.filters.origin'),
        options: ALL_ORIGINS.map((origin) => ({
          id: origin,
          label: t(`opsTargets.blocklist.originName.${origin}`),
        })),
      },
      {
        id: 'state',
        label: t('opsTargets.blocklist.filters.state'),
        multiple: false,
        options: [
          { id: 'true', label: t('opsTargets.blocklist.inForce') },
          { id: 'false', label: t('opsTargets.blocklist.expired') },
        ],
      },
    ],
    [t],
  );

  const filtered = q !== '' || Object.keys(filters).length > 0;

  return (
    <>
      <PageHeader
        title={t('routes.blocklist.title')}
        description={t('routes.blocklist.description')}
        demo={list.meta?.demo}
        meta={<Freshness freshness={list.meta?.freshness} />}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setAdding(true)}>
              {t('opsTargets.blocklist.add')}
            </Button>
          ) : undefined
        }
      />
      {effect ? (
        <Banner
          tone="ok"
          title={t('opsTargets.blocklist.effectTitle', { value: effect.value })}
          onDismiss={() => setEffect(null)}
        >
          {[
            t('opsTargets.blocklist.effectTargets', { count: effect.effect.targets_disabled }),
            effect.effect.assignments_deactivated > 0
              ? t('opsTargets.blocklist.effectAssignments', {
                  count: effect.effect.assignments_deactivated,
                })
              : '',
            t('opsTargets.blocklist.effectNodes', { count: effect.effect.nodes_bumped }),
          ]
            .filter((part) => part !== '')
            .join(' ')}
        </Banner>
      ) : null}
      <DataTable
        {...table}
        aria-label={t('opsTargets.blocklist.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.blocklist"
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={(next) =>
              setFilters(
                Object.fromEntries(Object.entries(next).filter(([, values]) => values.length > 0)),
              )
            }
            search={q}
            onSearchChange={(next) => setQ(next.trim())}
            searchPlaceholder={t('opsTargets.blocklist.search')}
          />
        }
        emptyTitle={t('opsTargets.blocklist.emptyTitle')}
        emptyDescription={
          filtered ? t('opsTargets.blocklist.emptyFiltered') : t('opsTargets.blocklist.emptyText')
        }
      />
      {canWrite ? (
        <>
          <AddDialog
            isOpen={adding}
            onOpenChange={setAdding}
            onAdded={(value, result) => {
              setEffect({ value, effect: result });
              list.reload();
            }}
          />
          <EditDialog
            entry={editing}
            onClose={() => setEditing(null)}
            onSaved={() => {
              setEditing(null);
              list.reload();
            }}
          />
          <ActionDialog
            isOpen={removing !== null}
            onOpenChange={(open) => {
              if (!open) setRemoving(null);
            }}
            title={t('opsTargets.blocklist.removeTitle', { value: removing?.value ?? '' })}
            description={t('opsTargets.blocklist.removeText')}
            confirmLabel={t('opsTargets.blocklist.remove')}
            tone="danger"
            successMessage={t('opsTargets.blocklist.removed')}
            onConfirm={async () => {
              if (!removing) return;
              await api.admin.blocklist.remove(removing.id);
              list.reload();
            }}
          />
        </>
      ) : null}
    </>
  );
}

function AddDialog({
  isOpen,
  onOpenChange,
  onAdded,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onAdded: (value: string, effect: BlocklistEffect) => void;
}) {
  const t = useT();
  const api = useApiClient();
  const [kind, setKind] = useState<Kind>('hostname');
  const [value, setValue] = useState('');
  const [origin, setOrigin] = useState<string>('admin');
  const [reason, setReason] = useState('');
  const [requestedBy, setRequestedBy] = useState('');
  const [expires, setExpires] = useState('');
  const [errors, setErrors] = useState<FieldErrors>({});

  useOnChange(isOpen, (open) => {
    if (!open) return;
    setKind('hostname');
    setValue('');
    setOrigin('admin');
    setReason('');
    setRequestedBy('');
    setExpires('');
    setErrors({});
  });

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={t('opsTargets.blocklist.addTitle')}
      description={t('opsTargets.blocklist.addText')}
      submitLabel={t('opsTargets.blocklist.addSubmit')}
      onFieldErrors={setErrors}
      onSubmit={async () => {
        const envelope = await api.admin.blocklist.create({
          kind,
          value: value.trim(),
          origin,
          reason: reason.trim(),
          requested_by: requestedBy.trim(),
          expires_at: fromLocalInput(expires),
        });
        onAdded(envelope.data.value, envelope.data.effect);
      }}
    >
      <div className={styles.grid}>
        <Select
          label={t('opsTargets.blocklist.kindLabel')}
          items={KINDS.map((id) => ({ id, label: t(`opsTargets.blocklist.kind.${id}`) }))}
          selectedKey={kind}
          onSelectionChange={setKind}
          errorMessage={errors.kind}
          fullWidth
        />
        <Input
          label={t('opsTargets.blocklist.value')}
          value={value}
          onChange={setValue}
          placeholder={t(`opsTargets.blocklist.placeholder.${kind}`)}
          mono
          isRequired
          errorMessage={errors.value}
        />
        <Select
          label={t('opsTargets.blocklist.origin')}
          items={ORIGINS.map((id) => ({ id, label: t(`opsTargets.blocklist.originName.${id}`) }))}
          selectedKey={origin}
          onSelectionChange={setOrigin}
          errorMessage={errors.origin}
          fullWidth
        />
        <Input
          label={t('opsTargets.blocklist.expiresAt')}
          type="datetime-local"
          value={expires}
          onChange={setExpires}
          description={t('opsTargets.blocklist.expiresHint')}
          errorMessage={errors.expires_at}
        />
        <Textarea
          className={styles.full}
          label={t('opsTargets.blocklist.reason')}
          value={reason}
          onChange={setReason}
          rows={3}
          isRequired
          maxLength={500}
          errorMessage={errors.reason}
        />
        <Input
          className={styles.full}
          label={t('opsTargets.blocklist.requestedBy')}
          value={requestedBy}
          onChange={setRequestedBy}
          maxLength={200}
          description={t('opsTargets.blocklist.requestedByHint')}
          errorMessage={errors.requested_by}
        />
      </div>
    </FormDialog>
  );
}

function EditDialog({
  entry,
  onClose,
  onSaved,
}: {
  entry: BlocklistEntry | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const [shown, setShown] = useState<BlocklistEntry | null>(entry);
  const [reason, setReason] = useState('');
  const [requestedBy, setRequestedBy] = useState('');
  const [expires, setExpires] = useState('');
  const [errors, setErrors] = useState<FieldErrors>({});

  useOnChange(entry, (next) => {
    if (!next) return;
    setShown(next);
    setReason(next.reason);
    setRequestedBy(next.requested_by);
    setExpires(toLocalInput(next.expires_at));
    setErrors({});
  });

  return (
    <FormDialog
      isOpen={entry !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('opsTargets.blocklist.editTitle', { value: shown?.value ?? '' })}
      description={t('opsTargets.blocklist.editText')}
      submitLabel={t('common.save')}
      onFieldErrors={setErrors}
      successMessage={t('opsTargets.blocklist.saved')}
      onSubmit={async () => {
        if (!shown) return;
        await api.admin.blocklist.update(shown.id, {
          reason: reason.trim(),
          requested_by: requestedBy.trim(),
          expires_at: fromLocalInput(expires),
        });
        onSaved();
      }}
    >
      <Textarea
        label={t('opsTargets.blocklist.reason')}
        value={reason}
        onChange={setReason}
        rows={3}
        isRequired
        maxLength={500}
        errorMessage={errors.reason}
      />
      <div className={styles.grid}>
        <Input
          label={t('opsTargets.blocklist.requestedBy')}
          value={requestedBy}
          onChange={setRequestedBy}
          maxLength={200}
          errorMessage={errors.requested_by}
        />
        <Input
          label={t('opsTargets.blocklist.expiresAt')}
          type="datetime-local"
          value={expires}
          onChange={setExpires}
          description={t('opsTargets.blocklist.expiresHint')}
          errorMessage={errors.expires_at}
        />
      </div>
    </FormDialog>
  );
}

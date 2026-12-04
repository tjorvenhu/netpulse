'use client';

import { Ellipsis, Eye, Plus, Trash2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, Rollout, RolloutCreate, RolloutPatch } from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  DataTable,
  DefinitionList,
  Drawer,
  FilterBar,
  IconButton,
  Input,
  Menu,
  NoData,
  PageHeader,
  Select,
  Switch,
  Tag,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type MenuEntry,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { FormDialog, type FieldErrors } from '@/components/work/FormDialog';
import { parseInteger } from '@/components/work/forms';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import { StateLabel } from './parts';
import styles from './platform.module.css';

const STATUSES = ['draft', 'running', 'paused', 'completed', 'aborted'] as const;
/** The steps of "raise share". The server takes any whole percent. */
const STEPS = [1, 5, 10, 25, 50, 100];
const ALL_NODES = '__all__';

function nextStep(percent: number): number | null {
  return STEPS.find((step) => step > percent) ?? null;
}

/** Numeric entries of `stats`. Nothing in the backend writes them yet, so this is usually empty. */
function progressEntries(stats: Record<string, unknown>): [string, number][] {
  return Object.entries(stats).filter((entry): entry is [string, number] => typeof entry[1] === 'number');
}

function Percent({ value }: { value: number | null }) {
  return <Value value={value} format={(v) => ({ value: String(v), unit: '%' })} />;
}

function Progress({ stats }: { stats: Record<string, unknown> }) {
  const t = useT();
  const entries = progressEntries(stats);
  if (entries.length === 0) return <NoData label={t('platform.rollouts.progressNone')} />;
  return (
    <span className={styles.toolbar}>
      {entries.map(([key, value]) => (
        <span key={key}>
          <span className={styles.mono}>{key}</span> <Value value={value} />
        </span>
      ))}
    </span>
  );
}

export interface RolloutsViewProps {
  initial: Envelope<Rollout[]> | undefined;
}

export function RolloutsView({ initial }: RolloutsViewProps) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('releases.write');
  const act = useAction();

  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => ({ status: filters.status }), [filters]);
  const { table, list } = useListTable(
    'admin/rollouts',
    (client, request, signal) => client.admin.rollouts.list({ ...params, ...request }, { signal }),
    { initial, params },
  );
  const { reload } = list;

  const [shown, setShown] = useState<Rollout | null>(null);
  const [editing, setEditing] = useState<Rollout | null>(null);
  const [creating, setCreating] = useState(false);

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('platform.rollouts.filters.status'),
        options: STATUSES.map((id) => ({ id, label: t(`platform.rolloutStatus.${id}`) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<Rollout>[]>(() => {
    const change = async (rollout: Rollout, body: Partial<RolloutPatch>, success: string, confirm?: 'complete' | 'abort') => {
      const result = await act(() => api.admin.rollouts.update(rollout.id, body), {
        confirm: confirm
          ? {
              title: t(`platform.rollouts.${confirm}Title`, { version: rollout.release_version }),
              description: t(`platform.rollouts.${confirm}Text`),
              confirmLabel: t(`platform.rollouts.${confirm}`),
              tone: confirm === 'abort' ? 'danger' : 'default',
            }
          : undefined,
        success,
        failure: t('platform.rollouts.failed'),
      });
      if (result.ok) reload();
    };
    const remove = async (rollout: Rollout) => {
      const result = await act(() => api.admin.rollouts.remove(rollout.id), {
        confirm: {
          title: t('platform.rollouts.deleteTitle', { version: rollout.release_version }),
          description: t('platform.rollouts.deleteText'),
          confirmLabel: t('platform.rollouts.delete'),
          tone: 'danger',
        },
        success: t('platform.rollouts.deleted'),
        failure: t('platform.rollouts.failed'),
      });
      if (result.ok) reload();
    };

    /** Only the transitions the server allows from the current state. */
    const menu = (rollout: Rollout): MenuEntry[] => {
      const entries: MenuEntry[] = [];
      const open = rollout.status === 'draft' || rollout.status === 'running' || rollout.status === 'paused';
      const step = nextStep(rollout.percent);
      if (open && step !== null) {
        entries.push({
          id: 'raise',
          label: t('platform.rollouts.raise', { percent: step }),
          onAction: () => void change(rollout, { percent: step }, t('platform.rollouts.raised', { percent: step })),
        });
      }
      if (open) entries.push({ id: 'edit', label: t('platform.rollouts.edit'), onAction: () => setEditing(rollout) });
      if (rollout.status === 'draft') {
        entries.push({
          id: 'start',
          label: t('platform.rollouts.start'),
          onAction: () => void change(rollout, { status: 'running' }, t('platform.rollouts.started')),
        });
      }
      if (rollout.status === 'running') {
        entries.push(
          {
            id: 'pause',
            label: t('platform.rollouts.pause'),
            onAction: () => void change(rollout, { status: 'paused' }, t('platform.rollouts.paused')),
          },
          {
            id: 'complete',
            label: t('platform.rollouts.complete'),
            onAction: () => void change(rollout, { status: 'completed' }, t('platform.rollouts.completed'), 'complete'),
          },
        );
      }
      if (rollout.status === 'paused') {
        entries.push({
          id: 'resume',
          label: t('platform.rollouts.resume'),
          onAction: () => void change(rollout, { status: 'running' }, t('platform.rollouts.resumed')),
        });
      }
      if (open) {
        entries.push({ type: 'separator', id: 'separator' });
        entries.push({
          id: 'abort',
          label: t('platform.rollouts.abort'),
          danger: true,
          onAction: () => void change(rollout, { status: 'aborted' }, t('platform.rollouts.aborted'), 'abort'),
        });
      }
      if (rollout.status !== 'running' && rollout.status !== 'paused') {
        entries.push({
          id: 'delete',
          label: t('platform.rollouts.delete'),
          icon: <Trash2 aria-hidden="true" />,
          danger: true,
          onAction: () => void remove(rollout),
        });
      }
      return entries;
    };

    return [
      {
        id: 'release_version',
        header: t('platform.rollouts.columns.release'),
        accessor: (row) => row.release_version,
        cell: (row) => (
          <span className={styles.toolbar}>
            <span className={styles.mono}>{row.release_version}</span>
            <Tag size="sm" tone={row.release_channel === 'stable' ? 'neutral' : 'info'}>
              {t.dynamic(`platform.channel.${row.release_channel}`, undefined, row.release_channel)}
            </Tag>
          </span>
        ),
        hideable: false,
        width: 210,
      },
      {
        id: 'group',
        header: t('platform.rollouts.columns.group'),
        accessor: (row) => row.group_name ?? t('platform.rollouts.allNodes'),
        width: 160,
      },
      {
        id: 'status',
        header: t('platform.rollouts.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => (
          <StateLabel state={row.status} label={t.dynamic(`platform.rolloutStatus.${row.status}`, undefined, row.status)} />
        ),
        width: 150,
      },
      {
        id: 'percent',
        header: t('platform.rollouts.columns.percent'),
        accessor: (row) => row.percent,
        cell: (row) => <Percent value={row.percent} />,
        align: 'end',
        width: 90,
      },
      {
        id: 'max_failure_pct',
        header: t('platform.rollouts.columns.maxFailure'),
        accessor: (row) => row.max_failure_pct,
        cell: (row) => <Percent value={row.max_failure_pct} />,
        align: 'end',
        width: 130,
        defaultHidden: true,
      },
      {
        id: 'progress',
        header: t('platform.rollouts.columns.progress'),
        accessor: (row) => progressEntries(row.stats).length,
        cell: (row) => <Progress stats={row.stats} />,
        width: 200,
      },
      {
        id: 'started_at',
        header: t('platform.rollouts.columns.started'),
        accessor: (row) => row.started_at,
        cell: (row) => <TimeAgo at={row.started_at} />,
        width: 140,
      },
      {
        id: 'created_at',
        header: t('platform.rollouts.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
        defaultHidden: true,
      },
      {
        id: 'actions',
        header: t('work.actions'),
        accessor: () => null,
        cell: (row) => {
          const entries = canWrite ? menu(row) : [];
          const label = t('platform.rollouts.actions', { version: row.release_version });
          return (
            <span className={workStyles.cellActions}>
              <IconButton label={t('platform.rollouts.details')} size="sm" onPress={() => setShown(row)}>
                <Eye />
              </IconButton>
              {entries.length > 0 ? (
                <Menu
                  aria-label={label}
                  items={entries}
                  trigger={
                    <IconButton label={label} size="sm">
                      <Ellipsis />
                    </IconButton>
                  }
                />
              ) : null}
            </span>
          );
        },
        hideable: false,
        width: canWrite ? 96 : 64,
      },
    ];
  }, [t, act, api, reload, canWrite]);

  return (
    <>
      <PageHeader
        title={t('routes.rollouts.title')}
        description={t('routes.rollouts.description')}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setCreating(true)}>
              {t('platform.rollouts.create')}
            </Button>
          ) : null
        }
        demo={table.demo}
      />
      <Banner tone="info" title={t('platform.rollouts.notExecutedTitle')}>
        {t('platform.rollouts.notExecutedText')}
      </Banner>
      <DataTable
        {...table}
        aria-label={t('platform.rollouts.list')}
        columns={columns}
        getRowId={(row) => row.id}
        onRowAction={(row) => setShown(row)}
        toolbar={<FilterBar filters={filterDefs} value={filters} onChange={setFilters} />}
        emptyTitle={t('platform.rollouts.empty')}
        emptyDescription={t('platform.rollouts.emptyText')}
      />
      <RolloutDrawer rollout={shown} onClose={() => setShown(null)} />
      {canWrite ? (
        <>
          <CreateDialog isOpen={creating} onOpenChange={setCreating} onDone={reload} />
          {editing ? <EditForm key={editing.id} rollout={editing} onClose={() => setEditing(null)} onDone={reload} /> : null}
        </>
      ) : null}
    </>
  );
}

// ---------------------------------------------------------------------------
// Detail
// ---------------------------------------------------------------------------

function RolloutDrawer({ rollout, onClose }: { rollout: Rollout | null; onClose: () => void }) {
  const t = useT();
  const entries = rollout ? progressEntries(rollout.stats) : [];
  return (
    <Drawer
      isOpen={rollout !== null}
      onOpenChange={(open) => (open ? undefined : onClose())}
      title={rollout ? t('platform.rollouts.editTitle', { version: rollout.release_version }) : ''}
    >
      {rollout ? (
        <div className={styles.drawer}>
          <DefinitionList
            variant="columns"
            items={[
              {
                id: 'status',
                term: t('platform.rollouts.columns.status'),
                value: (
                  <StateLabel
                    state={rollout.status}
                    label={t.dynamic(`platform.rolloutStatus.${rollout.status}`, undefined, rollout.status)}
                  />
                ),
              },
              {
                id: 'release',
                term: t('platform.rollouts.columns.release'),
                value: <span className={styles.mono}>{rollout.release_version}</span>,
              },
              {
                id: 'group',
                term: t('platform.rollouts.columns.group'),
                value: rollout.group_name ?? t('platform.rollouts.allNodes'),
              },
              { id: 'percent', term: t('platform.rollouts.columns.percent'), value: <Percent value={rollout.percent} /> },
              {
                id: 'failure',
                term: t('platform.rollouts.columns.maxFailure'),
                value: <Percent value={rollout.max_failure_pct} />,
              },
              { id: 'created', term: t('platform.rollouts.columns.created'), value: <TimeAgo at={rollout.created_at} /> },
              { id: 'started', term: t('platform.rollouts.columns.started'), value: <TimeAgo at={rollout.started_at} /> },
              { id: 'finished', term: t('platform.rollouts.columns.finished'), value: <TimeAgo at={rollout.finished_at} /> },
              {
                id: 'by',
                term: t('platform.rollouts.detail.createdBy'),
                value: rollout.created_by ? <span className={styles.mono}>{rollout.created_by}</span> : <NoData />,
              },
            ]}
          />
          <section>
            <h3 className={styles.drawerTitle}>{t('platform.rollouts.detail.stats')}</h3>
            {entries.length === 0 ? (
              <p className={workStyles.note}>{t('platform.rollouts.detail.noStats')}</p>
            ) : (
              <DefinitionList
                variant="rows"
                dense
                items={entries.map(([key, value]) => ({ id: key, term: key, value: <Value value={value} /> }))}
              />
            )}
          </section>
        </div>
      ) : null}
    </Drawer>
  );
}

// ---------------------------------------------------------------------------
// Create and edit
// ---------------------------------------------------------------------------

function CreateDialog({
  isOpen,
  onOpenChange,
  onDone,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();

  const releases = useQuery(
    isOpen ? 'admin/rollouts/releases' : null,
    (client, signal) => client.admin.releases.list({ status: 'available', limit: 200 }, { signal }),
  );
  const groups = useQuery(isOpen ? 'admin/rollouts/groups' : null, (client, signal) =>
    client.admin.records('node-groups', { limit: 200 }, { signal }),
  );

  const releaseItems = useMemo(
    () =>
      (releases.data ?? []).map((release) => ({
        id: release.id,
        label: release.version,
        description: t.dynamic(`platform.channel.${release.channel}`, undefined, release.channel),
      })),
    [releases.data, t],
  );
  const groupItems = useMemo(
    () => [
      { id: ALL_NODES, label: t('platform.rollouts.allNodes') },
      ...(groups.data ?? []).flatMap((row) =>
        typeof row.id === 'string' ? [{ id: row.id, label: typeof row.name === 'string' ? row.name : row.id }] : [],
      ),
    ],
    [groups.data, t],
  );

  const [releaseId, setReleaseId] = useState<string | null>(null);
  const [groupId, setGroupId] = useState<string>(ALL_NODES);
  const [percent, setPercent] = useState('5');
  const [maxFailure, setMaxFailure] = useState('10');
  const [startNow, setStartNow] = useState(false);
  const [local, setLocal] = useState<FieldErrors>({});

  const reset = () => {
    setReleaseId(null);
    setGroupId(ALL_NODES);
    setPercent('5');
    setMaxFailure('10');
    setStartNow(false);
    setLocal({});
  };

  const submit = async () => {
    const share = parseInteger(percent, 0, 100);
    const failure = parseInteger(maxFailure, 0, 100);
    const errors: FieldErrors = {};
    if (share === null) errors.percent = t('work.invalidNumber', { min: 0, max: 100 });
    if (failure === null) errors.max_failure_pct = t('work.invalidNumber', { min: 0, max: 100 });
    if (!releaseId) errors.release_id = t('work.required');
    setLocal(errors);
    if (share === null || failure === null || !releaseId) throw new Error(t('work.failed'));
    const body: Partial<RolloutCreate> & Pick<RolloutCreate, 'release_id'> = {
      release_id: releaseId,
      group_id: groupId === ALL_NODES ? null : groupId,
      percent: share,
      max_failure_pct: failure,
      status: startNow ? 'running' : 'draft',
    };
    const created = await api.admin.rollouts.create(body);
    toast.ok(t('platform.rollouts.created', { version: created.data.release_version }));
    reset();
    onDone();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={(open) => {
        if (!open) reset();
        onOpenChange(open);
      }}
      title={t('platform.rollouts.createTitle')}
      submitLabel={startNow ? t('platform.rollouts.start') : t('platform.rollouts.create')}
      onSubmit={submit}
      canSubmit={releaseId !== null}
    >
      {(server) => {
        const errors = { ...server, ...local };
        const noRelease = releases.data !== undefined && releaseItems.length === 0;
        return (
          <>
            <Select
              label={t('platform.rollouts.fields.release')}
              description={noRelease ? t('platform.rollouts.fields.noReleases') : t('platform.rollouts.fields.releaseHint')}
              items={releaseItems}
              selectedKey={releaseId}
              onSelectionChange={(key) => setReleaseId(String(key))}
              errorMessage={errors.release_id}
              isDisabled={noRelease}
              fullWidth
              isRequired
            />
            <Select
              label={t('platform.rollouts.fields.group')}
              items={groupItems}
              selectedKey={groupId}
              onSelectionChange={(key) => setGroupId(String(key))}
              errorMessage={errors.group_id}
              fullWidth
            />
            <div className={workStyles.row}>
              <Input
                label={t('platform.rollouts.fields.percent')}
                value={percent}
                onChange={setPercent}
                errorMessage={errors.percent}
                suffix="%"
              />
              <Input
                label={t('platform.rollouts.fields.maxFailure')}
                value={maxFailure}
                onChange={setMaxFailure}
                errorMessage={errors.max_failure_pct}
                suffix="%"
              />
            </div>
            <Switch isSelected={startNow} onChange={setStartNow} description={t('platform.rollouts.fields.startNowHint')}>
              {t('platform.rollouts.fields.startNow')}
            </Switch>
          </>
        );
      }}
    </FormDialog>
  );
}

function EditForm({ rollout, onClose, onDone }: { rollout: Rollout; onClose: () => void; onDone: () => void }) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [percent, setPercent] = useState(String(rollout.percent));
  const [maxFailure, setMaxFailure] = useState(String(rollout.max_failure_pct));
  const [local, setLocal] = useState<FieldErrors>({});

  const submit = async () => {
    const share = parseInteger(percent, 0, 100);
    const failure = parseInteger(maxFailure, 0, 100);
    const errors: FieldErrors = {};
    if (share === null) errors.percent = t('work.invalidNumber', { min: 0, max: 100 });
    if (failure === null) errors.max_failure_pct = t('work.invalidNumber', { min: 0, max: 100 });
    setLocal(errors);
    if (share === null || failure === null) throw new Error(t('work.failed'));
    if (share === rollout.percent && failure === rollout.max_failure_pct) return;
    await api.admin.rollouts.update(rollout.id, { percent: share, max_failure_pct: failure });
    toast.ok(t('platform.rollouts.saved'));
    onDone();
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => (open ? undefined : onClose())}
      title={t('platform.rollouts.editTitle', { version: rollout.release_version })}
      submitLabel={t('common.save')}
      onSubmit={submit}
      size="sm"
    >
      {(server) => {
        const errors = { ...server, ...local };
        return (
          <div className={workStyles.row}>
            <Input
              label={t('platform.rollouts.fields.percent')}
              value={percent}
              onChange={setPercent}
              errorMessage={errors.percent}
              suffix="%"
            />
            <Input
              label={t('platform.rollouts.fields.maxFailure')}
              value={maxFailure}
              onChange={setMaxFailure}
              errorMessage={errors.max_failure_pct}
              suffix="%"
            />
          </div>
        );
      }}
    </FormDialog>
  );
}

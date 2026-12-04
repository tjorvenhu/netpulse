'use client';

import { Ellipsis, Eye, Plus, Trash2, TriangleAlert } from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, Rollout, RolloutCreate, RolloutListParams, RolloutPatch } from '@netpulse/api-client';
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

const COUNTS = ['nodes', 'fetched', 'staged', 'updated', 'failed', 'finished'] as const;

interface AutoPause {
  at: string | null;
  failed: number | null;
  finished: number | null;
  failure_pct: number | null;
  max_failure_pct: number | null;
}

/**
 * `stats` as the controller writes them from the update reports (releases.Counts in the
 * backend). Empty until the first node fetched the release.
 */
interface RolloutProgress {
  counts: Record<(typeof COUNTS)[number], number | null>;
  failurePct: number | null;
  errors: [reason: string, count: number][];
  updatedAt: string | null;
  autoPaused: AutoPause | null;
}

function num(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null;
}

function progressOf(stats: Record<string, unknown>): RolloutProgress | null {
  if (num(stats.nodes) === null) return null;
  const counts = Object.fromEntries(COUNTS.map((key) => [key, num(stats[key])])) as RolloutProgress['counts'];
  const rawErrors = typeof stats.errors === 'object' && stats.errors !== null ? (stats.errors as Record<string, unknown>) : {};
  const errors = Object.entries(rawErrors)
    .flatMap(([reason, count]): [string, number][] => (num(count) === null ? [] : [[reason, count as number]]))
    .sort((a, b) => b[1] - a[1]);
  const pause = typeof stats.auto_paused === 'object' && stats.auto_paused !== null ? (stats.auto_paused as Record<string, unknown>) : null;
  return {
    counts,
    failurePct: num(stats.failure_pct),
    errors,
    updatedAt: typeof stats.updated_at === 'string' ? stats.updated_at : null,
    autoPaused: pause
      ? {
          at: typeof pause.at === 'string' ? pause.at : null,
          failed: num(pause.failed),
          finished: num(pause.finished),
          failure_pct: num(pause.failure_pct),
          max_failure_pct: num(pause.max_failure_pct),
        }
      : null,
  };
}

function Percent({ value }: { value: number | null }) {
  return <Value value={value} format={(v) => ({ value: String(v), unit: '%' })} />;
}

function Progress({ stats }: { stats: Record<string, unknown> }) {
  const t = useT();
  const progress = progressOf(stats);
  if (!progress) return <NoData label={t('platform.rollouts.progressNone')} />;
  const { updated, nodes, failed } = progress.counts;
  return (
    <span className={styles.progress}>
      <span>{t('platform.rollouts.progress', { updated: updated ?? 0, nodes: nodes ?? 0 })}</span>
      {failed ? (
        <span className={styles.state}>
          <TriangleAlert className={styles.warn} aria-hidden="true" />
          {t('platform.rollouts.progressFailed', { count: failed })}
        </span>
      ) : null}
    </span>
  );
}

function GroupName({ rollout }: { rollout: Rollout }) {
  const t = useT();
  if (rollout.group_missing) {
    return (
      <span className={styles.state}>
        <TriangleAlert className={styles.warn} aria-hidden="true" />
        {t('platform.rollouts.groupMissing')}
      </span>
    );
  }
  return <>{rollout.group_name ?? t('platform.rollouts.allNodes')}</>;
}

export interface RolloutsViewProps {
  initial: Envelope<Rollout[]> | undefined;
}

/** The order of the server without ?sort=, which the first page from the server component has. */
const ROLLOUT_DEFAULT_SORT = { id: 'created_at', desc: true };

export function RolloutsView({ initial }: RolloutsViewProps) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('releases.write');
  const act = useAction();

  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => ({ status: filters.status }), [filters]);
  const { table, list } = useListTable(
    'admin/rollouts',
    (client, request, signal) =>
      client.admin.rollouts.list({ ...params, ...request, sort: request.sort as RolloutListParams['sort'] }, { signal }),
    { initial, params, defaultSort: ROLLOUT_DEFAULT_SORT },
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
        sortable: true,
        sortKey: 'release',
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
        sortable: true,
        accessor: (row) => (row.group_missing ? '' : (row.group_name ?? t('platform.rollouts.allNodes'))),
        cell: (row) => <GroupName rollout={row} />,
        width: 170,
      },
      {
        id: 'status',
        header: t('platform.rollouts.columns.status'),
        sortable: true,
        accessor: (row) => row.status,
        cell: (row) => (
          <StateLabel state={row.status} label={t.dynamic(`platform.rolloutStatus.${row.status}`, undefined, row.status)} />
        ),
        width: 150,
      },
      {
        id: 'percent',
        header: t('platform.rollouts.columns.percent'),
        sortable: true,
        accessor: (row) => row.percent,
        cell: (row) => <Percent value={row.percent} />,
        align: 'end',
        width: 90,
      },
      {
        id: 'max_failure_pct',
        header: t('platform.rollouts.columns.maxFailure'),
        sortable: true,
        accessor: (row) => row.max_failure_pct,
        cell: (row) => <Percent value={row.max_failure_pct} />,
        align: 'end',
        width: 130,
        defaultHidden: true,
      },
      {
        id: 'progress',
        header: t('platform.rollouts.columns.progress'),
        accessor: (row) => num(row.stats.updated),
        cell: (row) => <Progress stats={row.stats} />,
        width: 290,
      },
      {
        id: 'started_at',
        header: t('platform.rollouts.columns.started'),
        sortable: true,
        accessor: (row) => row.started_at,
        cell: (row) => <TimeAgo at={row.started_at} />,
        width: 140,
      },
      {
        id: 'created_at',
        header: t('platform.rollouts.columns.created'),
        sortable: true,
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
  const progress = rollout ? progressOf(rollout.stats) : null;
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
                value: <GroupName rollout={rollout} />,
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
          {rollout.group_missing ? (
            <Banner tone="warn" title={t('platform.rollouts.groupMissing')}>
              {t('platform.rollouts.groupMissingText')}
            </Banner>
          ) : null}
          {progress?.autoPaused ? (
            <Banner tone="warn" title={t('platform.rollouts.detail.autoPausedTitle')}>
              {t('platform.rollouts.detail.autoPausedText', {
                failed: progress.autoPaused.failed ?? 0,
                finished: progress.autoPaused.finished ?? 0,
                share: progress.autoPaused.failure_pct ?? 0,
                limit: progress.autoPaused.max_failure_pct ?? rollout.max_failure_pct,
              })}
            </Banner>
          ) : null}
          <section>
            <h3 className={styles.drawerTitle}>{t('platform.rollouts.detail.stats')}</h3>
            {progress === null ? (
              <p className={workStyles.note}>{t('platform.rollouts.detail.noStats')}</p>
            ) : (
              <div className={styles.drawer}>
                <DefinitionList
                  variant="columns"
                  dense
                  items={[
                    ...COUNTS.map((key) => ({
                      id: key,
                      term: t(`platform.rollouts.count.${key}`),
                      value: <Value value={progress.counts[key]} />,
                    })),
                    { id: 'failure', term: t('platform.rollouts.detail.failureShare'), value: <Percent value={progress.failurePct} /> },
                    { id: 'reported', term: t('platform.rollouts.detail.reported'), value: <TimeAgo at={progress.updatedAt} /> },
                  ]}
                />
                {progress.errors.length > 0 ? (
                  <section>
                    <h4 className={styles.drawerTitle}>{t('platform.rollouts.detail.errors')}</h4>
                    <DefinitionList
                      variant="rows"
                      dense
                      items={progress.errors.map(([reason, count]) => ({
                        id: reason,
                        term: t.dynamic(`platform.rollouts.reason.${reason}`, undefined, reason),
                        value: <Value value={count} />,
                      }))}
                    />
                  </section>
                ) : null}
              </div>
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
    client.admin.groups.list({ limit: 200 }, { signal }),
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
      ...(groups.data ?? []).map((group) => ({
        id: group.id,
        label: group.name,
        description: t('platform.rollouts.fields.groupMembers', { count: group.members }),
      })),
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
                description={t('platform.rollouts.fields.maxFailureHint')}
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
              description={t('platform.rollouts.fields.maxFailureHint')}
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

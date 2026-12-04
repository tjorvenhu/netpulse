'use client';

import { CirclePause, CirclePlay, Ellipsis, Eye, Pencil, Trash2 } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';

import {
  toApiError,
  type AdminOrganization,
  type AdminOrganizationDetail,
  type AdminOrganizationListParams,
  type AdminOrganizationMember,
  type AdminOrganizationNode,
  type AdminOrganizationUpdate,
  type Envelope,
  type NodeStatus,
} from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  Button,
  ConfirmDialog,
  CountryLabel,
  DataTable,
  DefinitionList,
  Drawer,
  FilterBar,
  IconButton,
  Input,
  Link,
  Menu,
  NodeStatusText,
  PageHeader,
  Section,
  Select,
  Switch,
  Tag,
  Textarea,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type MenuEntry,
} from '@netpulse/ui';

import { Mark } from '@/components/accounts/parts';
import { useCan } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import { ProblemView } from '@/components/work/ProblemView';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './community.module.css';
import { trustTone } from './labels';

type Translate = ReturnType<typeof useT>;

const KINDS = ['platform', 'community', 'enterprise'] as const;
const STATUSES = ['active', 'suspended'] as const;
type Kind = (typeof KINDS)[number];
type Status = (typeof STATUSES)[number];

const NODE_STATUSES: readonly string[] = [
  'pending',
  'online',
  'degraded',
  'offline',
  'maintenance',
  'updating',
  'quarantined',
  'revoked',
  'retired',
];

/** Length limits of the reasons on the server. */
const REASON_MIN = 3;
const REASON_MAX = 500;
const NAME_MAX = 80;

const isKind = (value: string): value is Kind => (KINDS as readonly string[]).includes(value);
const isStatus = (value: string): value is Status =>
  (STATUSES as readonly string[]).includes(value);

function kindLabel(t: Translate, kind: string): string {
  return t.dynamic(`organizations.kind.${kind}`, undefined, kind);
}

function roleLabel(t: Translate, role: string): string {
  return t.dynamic(`organizations.memberRole.${role}`, undefined, role);
}

function StatusLabel({ org }: { org: AdminOrganization }) {
  const t = useT();
  if (org.status === 'suspended') {
    return (
      <span title={org.suspended_reason || undefined}>
        <Mark kind="blocked" label={t('organizations.status.suspended')} />
      </span>
    );
  }
  if (org.status === 'active') return <Mark kind="ok" label={t('organizations.status.active')} />;
  return <Mark kind="waiting" label={org.status} />;
}

function PublicLabel({ org }: { org: AdminOrganization }) {
  const t = useT();
  return org.is_public ? (
    <Mark kind="on" label={t('organizations.public.listed')} />
  ) : (
    <Mark kind="off" label={t('organizations.public.hidden')} />
  );
}

/** The order of the server without ?sort=: newest organizations first. */
const ORG_DEFAULT_SORT = { id: 'created_at', desc: true };

export interface OrganizationsViewProps {
  initial: Envelope<AdminOrganization[]> | undefined;
}

/**
 * Organizations of contributors: search and filter, members and nodes in a drawer, and the
 * moderation of community.write: rename, kind, public listing, suspend, reinstate, delete.
 */
export function OrganizationsView({ initial }: OrganizationsViewProps) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const canWrite = useCan('community.write');

  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(
    () => ({
      q: q.trim() || undefined,
      status: filters.status?.filter(isStatus),
      kind: filters.kind?.filter(isKind),
    }),
    [q, filters],
  );
  const { table, list } = useListTable(
    'admin/organizations',
    (client, request, signal) =>
      client.admin.organizations.list(
        {
          ...params,
          cursor: request.cursor,
          limit: request.limit,
          sort: request.sort as AdminOrganizationListParams['sort'],
        },
        { signal },
      ),
    { initial, params, defaultSort: ORG_DEFAULT_SORT },
  );
  const { reload } = list;

  const [shownId, setShownId] = useState<string | null>(null);
  const [editing, setEditing] = useState<AdminOrganization | null>(null);
  const [suspending, setSuspending] = useState<AdminOrganization | null>(null);
  const [deleting, setDeleting] = useState<AdminOrganization | null>(null);

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('organizations.filters.status'),
        options: STATUSES.map((id) => ({ id, label: t(`organizations.status.${id}`) })),
      },
      {
        id: 'kind',
        label: t('organizations.filters.kind'),
        options: KINDS.map((id) => ({ id, label: kindLabel(t, id) })),
      },
    ],
    [t],
  );

  const reinstate = useCallback(
    async (org: AdminOrganization) => {
      const result = await act(() => api.admin.organizations.update(org.id, { status: 'active' }), {
        confirm: {
          title: t('organizations.reinstateTitle', { name: org.name }),
          description: t('organizations.reinstateText'),
          confirmLabel: t('organizations.reinstate'),
        },
        success: t('organizations.reinstated', { name: org.name }),
        failure: t('organizations.failed'),
      });
      if (result.ok) reload();
    },
    [act, api, reload, t],
  );

  const columns = useMemo<DataTableColumn<AdminOrganization>[]>(() => {
    const menu = (org: AdminOrganization): MenuEntry[] => [
      {
        id: 'edit',
        label: t('organizations.edit'),
        icon: <Pencil aria-hidden="true" />,
        onAction: () => setEditing(org),
      },
      org.status === 'suspended'
        ? {
            id: 'reinstate',
            label: t('organizations.reinstate'),
            icon: <CirclePlay aria-hidden="true" />,
            onAction: () => void reinstate(org),
          }
        : {
            id: 'suspend',
            label: t('organizations.suspend'),
            icon: <CirclePause aria-hidden="true" />,
            danger: true,
            onAction: () => setSuspending(org),
          },
      { type: 'separator', id: 's1' },
      {
        id: 'delete',
        label: t('organizations.remove'),
        icon: <Trash2 aria-hidden="true" />,
        danger: true,
        onAction: () => setDeleting(org),
      },
    ];

    return [
      {
        id: 'name',
        sortable: true,
        header: t('organizations.columns.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 220,
      },
      {
        id: 'slug',
        sortable: true,
        header: t('organizations.columns.slug'),
        accessor: (row) => row.slug,
        mono: true,
        width: 170,
      },
      {
        id: 'kind',
        sortable: true,
        header: t('organizations.columns.kind'),
        accessor: (row) => row.kind,
        cell: (row) => (
          <Tag size="sm" tone={row.kind === 'platform' ? 'accent' : 'neutral'}>
            {kindLabel(t, row.kind)}
          </Tag>
        ),
        width: 130,
      },
      {
        id: 'owner',
        header: t('organizations.columns.owner'),
        accessor: (row) => row.owner?.name ?? null,
        cell: (row) =>
          row.owner ? (
            row.owner.name
          ) : (
            <span className={workStyles.quiet}>{t('organizations.noOwner')}</span>
          ),
        width: 230,
      },
      {
        id: 'members',
        sortable: true,
        header: t('organizations.columns.members'),
        accessor: (row) => row.members,
        cell: (row) => <Value value={row.members} unit="integer" />,
        align: 'end',
        width: 110,
      },
      {
        id: 'active_nodes',
        sortable: true,
        header: t('organizations.columns.nodes'),
        accessor: (row) => row.active_nodes,
        cell: (row) => <Value value={row.active_nodes} unit="integer" />,
        align: 'end',
        width: 120,
      },
      {
        id: 'status',
        sortable: true,
        header: t('organizations.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <StatusLabel org={row} />,
        width: 140,
      },
      {
        id: 'public',
        header: t('organizations.columns.public'),
        accessor: (row) => row.is_public,
        cell: (row) => <PublicLabel org={row} />,
        width: 140,
      },
      {
        id: 'created_at',
        sortable: true,
        header: t('organizations.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        defaultHidden: true,
        width: 140,
      },
      {
        id: 'actions',
        header: t('work.actions'),
        hideable: false,
        resizable: false,
        width: canWrite ? 96 : 56,
        cell: (row) => (
          <span className={workStyles.cellActions}>
            <IconButton
              label={t('organizations.details')}
              size="sm"
              onPress={() => setShownId(row.id)}
            >
              <Eye />
            </IconButton>
            {canWrite ? (
              <Menu
                aria-label={t('organizations.actions', { name: row.name })}
                items={menu(row)}
                trigger={
                  <IconButton label={t('organizations.actions', { name: row.name })} size="sm">
                    <Ellipsis />
                  </IconButton>
                }
              />
            ) : null}
          </span>
        ),
      },
    ];
  }, [t, canWrite, reinstate]);

  const shown = table.rows.find((row) => row.id === shownId) ?? null;

  return (
    <>
      <PageHeader
        title={t('routes.organizations.title')}
        description={t('routes.organizations.description')}
        demo={table.demo}
      />
      <DataTable
        {...table}
        aria-label={t('organizations.list')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.organizations"
        onRowAction={(row) => setShownId(row.id)}
        emptyTitle={t('organizations.empty')}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={setQ}
            searchPlaceholder={t('organizations.search')}
          />
        }
      />
      <Drawer
        isOpen={shown !== null}
        onOpenChange={(open) => (open ? undefined : setShownId(null))}
        title={shown ? shown.name : ''}
        size="lg"
        footer={
          shown && canWrite ? (
            <span className={workStyles.actions}>
              <Button iconStart={<Pencil />} onPress={() => setEditing(shown)}>
                {t('organizations.edit')}
              </Button>
              {shown.status === 'suspended' ? (
                <Button iconStart={<CirclePlay />} onPress={() => void reinstate(shown)}>
                  {t('organizations.reinstate')}
                </Button>
              ) : (
                <Button iconStart={<CirclePause />} onPress={() => setSuspending(shown)}>
                  {t('organizations.suspend')}
                </Button>
              )}
              <Button variant="danger" iconStart={<Trash2 />} onPress={() => setDeleting(shown)}>
                {t('organizations.remove')}
              </Button>
            </span>
          ) : undefined
        }
      >
        {shown ? <OrganizationDetails org={shown} /> : null}
      </Drawer>
      {canWrite && editing ? (
        <EditDialog
          key={editing.id}
          org={editing}
          onClose={() => setEditing(null)}
          onDone={reload}
        />
      ) : null}
      {canWrite && suspending ? (
        <SuspendDialog
          key={suspending.id}
          org={suspending}
          onClose={() => setSuspending(null)}
          onDone={reload}
        />
      ) : null}
      {canWrite && deleting ? (
        <DeleteDialog
          key={deleting.id}
          org={deleting}
          onClose={() => setDeleting(null)}
          onDone={() => {
            if (shownId === deleting.id) setShownId(null);
            reload();
          }}
        />
      ) : null}
    </>
  );
}

function OrganizationDetails({ org }: { org: AdminOrganization }) {
  const t = useT();
  const { data, error, isLoading, reload } = useQuery<AdminOrganizationDetail>(
    `admin/organizations/${org.id}`,
    (client, signal) => client.admin.organizations.get(org.id, { signal }),
  );

  const memberColumns = useMemo<DataTableColumn<AdminOrganizationMember>[]>(
    () => [
      {
        id: 'email',
        header: t('organizations.members.email'),
        accessor: (row) => row.email,
        cell: (row) => (
          <span className={styles.line}>
            <span>{row.email}</span>
            {row.display_name ? <span className={styles.quiet}>{row.display_name}</span> : null}
          </span>
        ),
        hideable: false,
        width: 280,
      },
      {
        id: 'role',
        header: t('organizations.members.role'),
        accessor: (row) => row.role,
        cell: (row) => (
          <Tag size="sm" tone={row.role === 'owner' ? 'accent' : 'neutral'}>
            {roleLabel(t, row.role)}
          </Tag>
        ),
        width: 130,
      },
      {
        id: 'joined_at',
        header: t('organizations.members.joined'),
        accessor: (row) => row.joined_at,
        cell: (row) => <TimeAgo at={row.joined_at} />,
        width: 140,
      },
    ],
    [t],
  );

  const nodeColumns = useMemo<DataTableColumn<AdminOrganizationNode>[]>(
    () => [
      {
        id: 'name',
        header: t('organizations.nodes.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.id)}`} variant="quiet" mono>
            {row.name}
          </Link>
        ),
        hideable: false,
        width: 200,
      },
      {
        id: 'status',
        header: t('organizations.nodes.status'),
        accessor: (row) => row.status,
        cell: (row) =>
          NODE_STATUSES.includes(row.status) ? (
            <NodeStatusText status={row.status as NodeStatus} size="sm" />
          ) : (
            row.status
          ),
        width: 140,
      },
      {
        id: 'trust',
        header: t('organizations.nodes.trust'),
        accessor: (row) => row.trust_level,
        cell: (row) => (
          <Tag tone={trustTone(row.trust_level)} size="sm">
            {t.dynamic(`state.trust.${row.trust_level}`, undefined, row.trust_level)}
          </Tag>
        ),
        width: 130,
      },
      {
        id: 'country',
        header: t('organizations.nodes.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 180,
      },
    ],
    [t],
  );

  return (
    <div className={styles.stack}>
      <DefinitionList
        variant="columns"
        items={[
          {
            id: 'slug',
            term: t('organizations.columns.slug'),
            value: <span className="np-mono">{org.slug}</span>,
          },
          { id: 'kind', term: t('organizations.columns.kind'), value: kindLabel(t, org.kind) },
          {
            id: 'status',
            term: t('organizations.columns.status'),
            value: <StatusLabel org={org} />,
          },
          ...(org.status === 'suspended'
            ? [
                {
                  id: 'reason',
                  term: t('organizations.detail.reason'),
                  value: org.suspended_reason || t('organizations.detail.noReason'),
                },
              ]
            : []),
          {
            id: 'public',
            term: t('organizations.columns.public'),
            value: <PublicLabel org={org} />,
          },
          {
            id: 'owner',
            term: t('organizations.columns.owner'),
            value: org.owner ? org.owner.name : t('organizations.noOwner'),
          },
          {
            id: 'members',
            term: t('organizations.columns.members'),
            value: <Value value={org.members} unit="integer" />,
          },
          {
            id: 'nodes',
            term: t('organizations.columns.nodes'),
            value: <Value value={org.active_nodes} unit="integer" />,
          },
          {
            id: 'invitations',
            term: t('organizations.detail.invitations'),
            value: <Value value={org.open_invitations} unit="integer" />,
          },
          {
            id: 'tokens',
            term: t('organizations.detail.tokens'),
            value: <Value value={org.active_tokens} unit="integer" />,
          },
          {
            id: 'created',
            term: t('organizations.columns.created'),
            value: <TimeAgo at={org.created_at} />,
          },
          {
            id: 'updated',
            term: t('organizations.detail.updated'),
            value: <TimeAgo at={org.updated_at} />,
          },
        ]}
      />
      {error && !data ? (
        <ProblemView problem={error.problem} onRetry={() => void reload()} compact />
      ) : (
        <>
          <Section
            title={t('organizations.members.title')}
            level={3}
            count={data?.members_list.length}
          >
            <DataTable
              aria-label={t('organizations.members.title')}
              columns={memberColumns}
              rows={data?.members_list ?? []}
              getRowId={(row) => row.user_id}
              loading={isLoading}
              emptyTitle={t('organizations.members.empty')}
              hideToolbar
              dense
            />
          </Section>
          <Section title={t('organizations.nodes.title')} level={3} count={data?.nodes.length}>
            <DataTable
              aria-label={t('organizations.nodes.title')}
              columns={nodeColumns}
              rows={data?.nodes ?? []}
              getRowId={(row) => row.id}
              loading={isLoading}
              emptyTitle={t('organizations.nodes.empty')}
              hideToolbar
              dense
            />
          </Section>
        </>
      )}
    </div>
  );
}

interface OrgDialogProps {
  org: AdminOrganization;
  onClose: () => void;
  onDone: () => void;
}

function EditDialog({ org, onClose, onDone }: OrgDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [name, setName] = useState(org.name);
  const [kind, setKind] = useState(org.kind);
  const [isPublic, setPublic] = useState(org.is_public);

  const changes: AdminOrganizationUpdate = {};
  if (name.trim() !== org.name) changes.name = name.trim();
  if (kind !== org.kind && isKind(kind)) changes.kind = kind;
  if (isPublic !== org.is_public) changes.is_public = isPublic;
  const changed = Object.keys(changes).length > 0;

  const kinds = KINDS.map((id) => ({ id, label: kindLabel(t, id) }));
  if (!isKind(org.kind)) kinds.push({ id: org.kind as Kind, label: org.kind });

  const submit = async () => {
    await api.admin.organizations.update(org.id, changes);
    toast.ok(t('organizations.saved'));
    onDone();
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('organizations.editTitle', { name: org.name })}
      description={org.slug}
      submitLabel={t('common.save')}
      onSubmit={submit}
      canSubmit={changed && name.trim() !== ''}
    >
      {(errors) => (
        <>
          <Input
            label={t('organizations.name')}
            description={t('organizations.nameHint')}
            value={name}
            onChange={setName}
            maxLength={NAME_MAX}
            isRequired
            errorMessage={errors.name}
          />
          <Select
            label={t('organizations.kindField')}
            description={t('organizations.kindHint')}
            items={kinds}
            selectedKey={kind}
            onSelectionChange={setKind}
            errorMessage={errors.kind}
            fullWidth
          />
          <Switch
            isSelected={isPublic}
            onChange={setPublic}
            description={t('organizations.publicHint')}
          >
            {t('organizations.publicField')}
          </Switch>
        </>
      )}
    </FormDialog>
  );
}

function SuspendDialog({ org, onClose, onDone }: OrgDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [reason, setReason] = useState('');
  const trimmed = reason.trim();

  const submit = async () => {
    await api.admin.organizations.update(org.id, {
      status: 'suspended',
      suspended_reason: trimmed,
    });
    toast.ok(t('organizations.suspended', { name: org.name }));
    onDone();
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('organizations.suspendTitle', { name: org.name })}
      description={t('organizations.suspendText')}
      submitLabel={t('organizations.suspend')}
      tone="danger"
      onSubmit={submit}
      canSubmit={trimmed !== ''}
    >
      {(errors) => (
        <Textarea
          label={t('organizations.reason')}
          description={t('organizations.suspendReasonHint')}
          value={reason}
          onChange={setReason}
          maxLength={REASON_MAX}
          rows={3}
          isRequired
          errorMessage={errors.suspended_reason}
        />
      )}
    </FormDialog>
  );
}

function DeleteDialog({ org, onClose, onDone }: OrgDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [reason, setReason] = useState('');
  const [problem, setProblem] = useState<string | null>(null);
  const trimmed = reason.trim();
  const valid = trimmed.length >= REASON_MIN;

  const confirm = async () => {
    if (!valid) {
      setProblem(t('organizations.reasonShort', { min: REASON_MIN }));
      throw new Error('reason');
    }
    setProblem(null);
    try {
      await api.admin.organizations.remove(org.id, trimmed);
    } catch (error) {
      const failed = toApiError(error).problem;
      setProblem(failed.detail || failed.title);
      throw error;
    }
    toast.ok(t('organizations.removed', { name: org.name }));
    onDone();
  };

  return (
    <ConfirmDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('organizations.removeTitle', { name: org.name })}
      confirmLabel={t('organizations.remove')}
      tone="danger"
      onConfirm={confirm}
      errorMessage={problem}
    >
      <div className={workStyles.form}>
        <p className={workStyles.note}>
          {t('organizations.removeText', { nodes: org.active_nodes })}
        </p>
        <Textarea
          label={t('organizations.reason')}
          description={t('organizations.removeReasonHint')}
          value={reason}
          onChange={setReason}
          maxLength={REASON_MAX}
          rows={3}
          isRequired
        />
      </div>
    </ConfirmDialog>
  );
}

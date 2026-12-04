'use client';

import {
  Ellipsis,
  Eye,
  KeyRound,
  LogOut,
  Mail,
  Plus,
  ShieldOff,
  Trash2,
  UserCheck,
  UserX,
} from 'lucide-react';
import { useMemo, useState } from 'react';

import type { Envelope, User, UserDetail, UserListParams } from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  Button,
  DataTable,
  DefinitionList,
  Drawer,
  ErrorState,
  FilterBar,
  IconButton,
  Input,
  Link,
  Menu,
  PageHeader,
  Select,
  Skeleton,
  Tag,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type MenuEntry,
} from '@netpulse/ui';

import { useCan, useSession } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import {
  canManageRole,
  LOCALES,
  localeLabel,
  Mark,
  roleLabel,
  ROLES,
  roleRank,
  USER_STATUSES,
} from './parts';

type Translate = ReturnType<typeof useT>;

function statusLabel(t: Translate, status: string): string {
  return t.dynamic(`accounts.userStatus.${status}`, undefined, status);
}

function StatusMark({ user }: { user: User }) {
  const t = useT();
  const [now] = useState(() => Date.now());
  // A scheduled deletion outranks the account status: the owner is signed out until it ends.
  if (user.deletion_scheduled_at) {
    return <Mark kind="pending" label={t('dataRights.users.marker')} />;
  }
  if (user.locked_until && Date.parse(user.locked_until) > now) {
    return (
      <Mark
        kind="blocked"
        label={t('accounts.users.lockedUntil', {
          time: new Date(user.locked_until).toISOString().slice(11, 16),
        })}
      />
    );
  }
  return <Mark kind={statusKind(user.status)} label={statusLabel(t, user.status)} />;
}

function statusKind(status: string): 'ok' | 'blocked' | 'pending' {
  return status === 'active' ? 'ok' : status === 'disabled' ? 'blocked' : 'pending';
}

function nameOf(t: Translate, user: User): string {
  return user.display_name || user.email || t('accounts.noName');
}

/** The order of the server without ?sort=: newest accounts first. */
const USER_DEFAULT_SORT = { id: 'created_at', desc: true };

export interface UsersViewProps {
  initial: Envelope<User[]> | undefined;
}

/** Accounts of staff and contributors: invite, change role and status, reset the second factor. */
export function UsersView({ initial }: UsersViewProps) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const session = useSession();
  const canWrite = useCan('users.write');
  const me = session.user.id;
  const myRole = session.user.role;

  const [q, setQ] = useState('');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(
    () => ({ q: q || undefined, role: filters.role, status: filters.status }),
    [q, filters],
  );
  const { table, list } = useListTable(
    'admin/users',
    (client, request, signal) =>
      client.admin.users.list(
        {
          ...params,
          cursor: request.cursor,
          limit: request.limit,
          sort: request.sort as UserListParams['sort'],
        },
        { signal },
      ),
    { initial, params, defaultSort: USER_DEFAULT_SORT },
  );
  const { reload } = list;

  const [shownId, setShownId] = useState<string | null>(null);
  const [editing, setEditing] = useState<User | null>(null);
  const [inviting, setInviting] = useState(false);

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'role',
        label: t('accounts.users.filters.role'),
        options: ROLES.map((id) => ({ id, label: roleLabel(t, id) })),
      },
      {
        id: 'status',
        label: t('accounts.users.filters.status'),
        options: USER_STATUSES.map((id) => ({ id, label: statusLabel(t, id) })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<User>[]>(() => {
    const blockReason = (user: User): string | null => {
      if (user.id === me) return t('accounts.users.ownAccount');
      if (!canManageRole(myRole, user.role)) return t('accounts.users.higherRole');
      return null;
    };
    const run = async (
      user: User,
      call: () => Promise<Envelope<unknown>>,
      texts: { title: string; text: string; confirm: string; done: string; danger?: boolean },
    ) => {
      const result = await act(call, {
        confirm: {
          title: texts.title,
          description: texts.text,
          confirmLabel: texts.confirm,
          tone: texts.danger ? 'danger' : 'default',
        },
        success: texts.done,
        failure: t('accounts.users.failed'),
      });
      if (result.ok) reload();
      return result.ok;
    };
    const menu = (user: User): MenuEntry[] => {
      const reason = blockReason(user);
      const blocked = reason !== null;
      const extra = reason ? { description: reason } : {};
      const name = nameOf(t, user);
      return [
        {
          id: 'edit',
          label: t('accounts.users.edit'),
          disabled: !canManageRole(myRole, user.role) && user.id !== me,
          onAction: () => setEditing(user),
        },
        { type: 'separator', id: 's1' },
        user.status === 'disabled'
          ? {
              id: 'enable',
              label: t('accounts.users.enable'),
              icon: <UserCheck aria-hidden="true" />,
              disabled: blocked,
              ...extra,
              onAction: () =>
                void (async () => {
                  const result = await act(
                    () => api.admin.users.update(user.id, { status: 'active' }),
                    {
                      success: t('accounts.users.enabled'),
                      failure: t('accounts.users.failed'),
                    },
                  );
                  if (result.ok) reload();
                })(),
            }
          : {
              id: 'disable',
              label: t('accounts.users.disable'),
              icon: <UserX aria-hidden="true" />,
              danger: true,
              disabled: blocked,
              ...extra,
              onAction: () =>
                void run(user, () => api.admin.users.update(user.id, { status: 'disabled' }), {
                  title: t('accounts.users.disableTitle', { name }),
                  text: t('accounts.users.disableText'),
                  confirm: t('accounts.users.disable'),
                  done: t('accounts.users.disabled'),
                  danger: true,
                }),
            },
        {
          id: 'mfa',
          label: t('accounts.users.resetMfa'),
          icon: <ShieldOff aria-hidden="true" />,
          disabled: blocked || !user.mfa_enabled,
          ...extra,
          onAction: () =>
            void run(user, () => api.admin.users.resetMfa(user.id), {
              title: t('accounts.users.resetMfaTitle', { name }),
              text: t('accounts.users.resetMfaText'),
              confirm: t('accounts.users.resetMfa'),
              done: t('accounts.users.mfaReset'),
              danger: true,
            }),
        },
        {
          id: 'sessions',
          label: t('accounts.users.revokeSessions'),
          icon: <LogOut aria-hidden="true" />,
          disabled: blocked,
          ...extra,
          onAction: () =>
            void run(user, () => api.admin.users.revokeSessions(user.id), {
              title: t('accounts.users.revokeTitle', { name }),
              text: t('accounts.users.revokeText'),
              confirm: t('accounts.users.revokeSessions'),
              done: t('accounts.users.revoked'),
            }),
        },
        {
          id: 'reset',
          label: t('accounts.users.sendReset'),
          icon: <Mail aria-hidden="true" />,
          disabled: blocked || user.status === 'disabled',
          ...extra,
          onAction: () =>
            void run(user, () => api.admin.users.sendPasswordReset(user.id), {
              title: t('accounts.users.sendResetTitle', { email: user.email }),
              text: t('accounts.users.sendResetText'),
              confirm: t('accounts.users.sendReset'),
              done: t('accounts.users.resetSent', { email: user.email }),
            }),
        },
        { type: 'separator', id: 's2' },
        {
          id: 'delete',
          label: t('accounts.users.remove'),
          icon: <Trash2 aria-hidden="true" />,
          danger: true,
          disabled: blocked,
          ...extra,
          onAction: () =>
            void (async () => {
              const ok = await run(user, () => api.admin.users.remove(user.id), {
                title: t('accounts.users.removeTitle', { name }),
                text: t('accounts.users.removeText'),
                confirm: t('accounts.users.remove'),
                done: t('accounts.users.removed'),
                danger: true,
              });
              if (ok && shownId === user.id) setShownId(null);
            })(),
        },
      ];
    };
    return [
      {
        id: 'name',
        sortable: true,
        sortKey: 'display_name',
        header: t('accounts.users.columns.name'),
        accessor: (row) => row.display_name,
        cell: (row) => (
          <span className={styles.mark}>
            {row.display_name || <span className={workStyles.quiet}>{t('accounts.noName')}</span>}
            {row.id === me ? (
              <Tag size="sm" tone="accent">
                {t('accounts.you')}
              </Tag>
            ) : null}
          </span>
        ),
        hideable: false,
        width: 210,
      },
      {
        id: 'email',
        sortable: true,
        header: t('accounts.users.columns.email'),
        accessor: (row) => row.email,
        width: 250,
      },
      {
        id: 'role',
        sortable: true,
        header: t('accounts.users.columns.role'),
        accessor: (row) => row.role,
        cell: (row) => (
          <Tag
            size="sm"
            tone={roleRank(row.role) >= roleRank('administrator') ? 'accent' : 'neutral'}
          >
            {roleLabel(t, row.role)}
          </Tag>
        ),
        width: 170,
      },
      {
        id: 'status',
        sortable: true,
        header: t('accounts.users.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => <StatusMark user={row} />,
        width: 190,
      },
      {
        id: 'mfa',
        header: t('accounts.users.columns.mfa'),
        accessor: (row) => row.mfa_enabled,
        cell: (row) =>
          row.mfa_enabled ? (
            <Mark kind="ok" label={t('accounts.users.mfaOn')} />
          ) : (
            <Mark
              kind={roleRank(row.role) >= roleRank('administrator') ? 'warn' : 'waiting'}
              label={t('accounts.users.mfaOff')}
            />
          ),
        width: 150,
      },
      {
        id: 'last_login_at',
        sortable: true,
        header: t('accounts.users.columns.lastLogin'),
        accessor: (row) => row.last_login_at,
        cell: (row) =>
          row.last_login_at ? (
            <TimeAgo at={row.last_login_at} />
          ) : (
            <span className={workStyles.quiet}>
              {row.has_password ? t('accounts.never') : t('accounts.users.invitationOpen')}
            </span>
          ),
        width: 170,
      },
      {
        id: 'created_at',
        sortable: true,
        header: t('accounts.users.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
        defaultHidden: true,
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
              label={t('accounts.users.details')}
              size="sm"
              onPress={() => setShownId(row.id)}
            >
              <Eye />
            </IconButton>
            {canWrite ? (
              <Menu
                aria-label={t('accounts.users.actions', { name: nameOf(t, row) })}
                items={menu(row)}
                trigger={
                  <IconButton
                    label={t('accounts.users.actions', { name: nameOf(t, row) })}
                    size="sm"
                  >
                    <Ellipsis />
                  </IconButton>
                }
              />
            ) : null}
          </span>
        ),
      },
    ];
  }, [t, act, api, reload, canWrite, me, myRole, shownId]);

  const shown = table.rows.find((row) => row.id === shownId) ?? null;

  return (
    <>
      <PageHeader
        title={t('routes.users.title')}
        description={t('routes.users.description')}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setInviting(true)}>
              {t('accounts.users.invite')}
            </Button>
          ) : null
        }
        demo={table.demo}
      />
      <DataTable
        {...table}
        aria-label={t('accounts.users.list')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.users"
        onRowAction={(row) => setShownId(row.id)}
        emptyTitle={t('accounts.users.empty')}
        toolbar={
          <FilterBar
            filters={filterDefs}
            value={filters}
            onChange={setFilters}
            search={q}
            onSearchChange={setQ}
            searchPlaceholder={t('accounts.users.search')}
          />
        }
      />
      <Drawer
        isOpen={shown !== null}
        onOpenChange={(open) => (open ? undefined : setShownId(null))}
        title={shown ? nameOf(t, shown) : ''}
        size="md"
        footer={
          shown && canWrite && (shown.id === me || canManageRole(myRole, shown.role)) ? (
            <Button
              iconStart={<KeyRound />}
              onPress={() => {
                setEditing(shown);
                setShownId(null);
              }}
            >
              {t('accounts.users.edit')}
            </Button>
          ) : undefined
        }
      >
        {shown ? <UserDetails user={shown} /> : null}
      </Drawer>
      {canWrite ? (
        <>
          <InviteDialog
            isOpen={inviting}
            onOpenChange={setInviting}
            myRole={myRole}
            onDone={reload}
          />
          {editing ? (
            <EditDialog
              key={editing.id}
              user={editing}
              own={editing.id === me}
              myRole={myRole}
              onClose={() => setEditing(null)}
              onDone={reload}
            />
          ) : null}
        </>
      ) : null}
    </>
  );
}

function UserDetails({ user }: { user: User }) {
  const t = useT();
  const { data, error, isLoading, reload } = useQuery<UserDetail>(
    `admin/users/${user.id}`,
    (api, signal) => api.admin.users.get(user.id, { signal }),
  );
  const yesNo = (value: boolean) => (
    <Mark kind={value ? 'ok' : 'waiting'} label={value ? t('accounts.yes') : t('accounts.no')} />
  );
  const counts = isLoading ? <Skeleton width={40} /> : null;
  return (
    <div className={styles.drawer}>
      <DefinitionList
        variant="stacked"
        items={[
          {
            id: 'email',
            term: t('accounts.users.columns.email'),
            value: <span className="np-mono">{user.email}</span>,
          },
          { id: 'role', term: t('accounts.users.columns.role'), value: roleLabel(t, user.role) },
          {
            id: 'status',
            term: t('accounts.users.columns.status'),
            value: user.deletion_scheduled_at ? (
              <Mark kind={statusKind(user.status)} label={statusLabel(t, user.status)} />
            ) : (
              <StatusMark user={user} />
            ),
          },
          ...(user.deletion_scheduled_at
            ? [
                {
                  id: 'deletion',
                  term: t('dataRights.users.scheduled'),
                  value: (
                    <span className={styles.mark}>
                      <Mark kind="pending" label={t('dataRights.users.marker')} />
                      <Link href="/data-rights" variant="quiet">
                        <TimeAgo at={user.deletion_scheduled_at} />
                      </Link>
                    </span>
                  ),
                },
              ]
            : []),
          {
            id: 'mfa',
            term: t('accounts.users.columns.mfa'),
            value: user.mfa_enabled ? (
              <Mark kind="ok" label={t('accounts.users.mfaOn')} />
            ) : (
              <Mark kind="waiting" label={t('accounts.users.mfaOff')} />
            ),
          },
          {
            id: 'verified',
            term: t('accounts.users.detail.emailVerified'),
            value: yesNo(user.email_verified),
          },
          {
            id: 'password',
            term: t('accounts.users.detail.password'),
            value: yesNo(user.has_password),
          },
          ...(user.must_change_password
            ? [{ id: 'must', term: t('accounts.users.detail.mustChange'), value: yesNo(true) }]
            : []),
          {
            id: 'locale',
            term: t('accounts.users.detail.locale'),
            value: localeLabel(t, user.locale),
          },
          {
            id: 'login',
            term: t('accounts.users.columns.lastLogin'),
            value: user.last_login_at ? <TimeAgo at={user.last_login_at} /> : t('accounts.never'),
          },
          {
            id: 'created',
            term: t('accounts.users.columns.created'),
            value: <TimeAgo at={user.created_at} />,
          },
          {
            id: 'updated',
            term: t('accounts.users.detail.updated'),
            value: <TimeAgo at={user.updated_at} />,
          },
          {
            id: 'sessions',
            term: t('accounts.users.detail.sessions'),
            value: counts ?? <Value value={data?.active_sessions ?? null} />,
          },
          {
            id: 'keys',
            term: t('accounts.users.detail.apiKeys'),
            value: counts ?? <Value value={data?.api_keys ?? null} />,
          },
          {
            id: 'nodes',
            term: t('accounts.users.detail.ownedNodes'),
            value: counts ?? <Value value={data?.owned_nodes ?? null} />,
          },
        ]}
      />
      {error ? (
        <ErrorState
          title={t('accounts.users.detail.loadFailed')}
          description={error.problem.detail}
          onRetry={() => void reload()}
        />
      ) : null}
    </div>
  );
}

function assignableRoles(t: Translate, myRole: string) {
  return ROLES.filter((role) => canManageRole(myRole, role)).map((id) => ({
    id,
    label: roleLabel(t, id),
  }));
}

function localeItems(t: Translate, current?: string) {
  const ids: string[] = [...LOCALES];
  if (current && !ids.includes(current)) ids.push(current);
  return ids.map((id) => ({ id, label: localeLabel(t, id) }));
}

interface InviteDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  myRole: string;
  onDone: () => void;
}

function InviteDialog({ isOpen, onOpenChange, myRole, onDone }: InviteDialogProps) {
  const t = useT();
  const api = useApiClient();
  const roles = assignableRoles(t, myRole);
  const [email, setEmail] = useState('');
  const [name, setName] = useState('');
  const [role, setRole] = useState<string>(
    roles.find((entry) => entry.id === 'analyst')?.id ?? roles[0]?.id ?? '',
  );
  const [locale, setLocale] = useState<string>('en');
  const toast = useToast();

  const submit = async () => {
    const created = await api.admin.users.invite({
      email: email.trim(),
      display_name: name.trim(),
      role,
      locale,
    });
    toast.ok(t('accounts.users.invited', { email: created.data.email }));
    setEmail('');
    setName('');
    onDone();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={t('accounts.users.inviteTitle')}
      description={t('accounts.users.inviteText')}
      submitLabel={t('accounts.users.invite')}
      onSubmit={submit}
      canSubmit={email.trim() !== '' && role !== ''}
    >
      {(errors) => (
        <>
          <Input
            label={t('accounts.users.email')}
            type="email"
            value={email}
            onChange={setEmail}
            autoComplete="off"
            isRequired
            maxLength={254}
            errorMessage={errors.email}
          />
          <Input
            label={t('accounts.users.displayName')}
            description={t('accounts.users.displayNameHint')}
            value={name}
            onChange={setName}
            maxLength={80}
            errorMessage={errors.display_name}
          />
          <div className={workStyles.row}>
            <Select
              label={t('accounts.users.roleField')}
              description={t('accounts.users.roleHint')}
              items={roles}
              selectedKey={role}
              onSelectionChange={setRole}
              errorMessage={errors.role}
              fullWidth
            />
            <Select
              label={t('accounts.users.language')}
              items={localeItems(t)}
              selectedKey={locale}
              onSelectionChange={setLocale}
              errorMessage={errors.locale}
              fullWidth
            />
          </div>
        </>
      )}
    </FormDialog>
  );
}

interface EditDialogProps {
  user: User;
  own: boolean;
  myRole: string;
  onClose: () => void;
  onDone: () => void;
}

function EditDialog({ user, own, myRole, onClose, onDone }: EditDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [name, setName] = useState(user.display_name);
  const [role, setRole] = useState(user.role);
  const [locale, setLocale] = useState(user.locale);
  const roles = own
    ? [{ id: user.role, label: roleLabel(t, user.role) }]
    : assignableRoles(t, myRole);
  const changes: { display_name?: string; role?: string; locale?: string } = {};
  if (name.trim() !== user.display_name) changes.display_name = name.trim();
  if (role !== user.role) changes.role = role;
  if (locale !== user.locale) changes.locale = locale;
  const changed = Object.keys(changes).length > 0;

  const submit = async () => {
    await api.admin.users.update(user.id, changes);
    toast.ok(t('accounts.users.saved'));
    onDone();
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('accounts.users.editTitle', { name: nameOf(t, user) })}
      description={user.email}
      submitLabel={t('common.save')}
      onSubmit={submit}
      canSubmit={changed}
    >
      {(errors) => (
        <>
          <Input
            label={t('accounts.users.displayName')}
            description={t('accounts.users.displayNameHint')}
            value={name}
            onChange={setName}
            maxLength={80}
            errorMessage={errors.display_name}
          />
          <div className={workStyles.row}>
            <Select
              label={t('accounts.users.roleField')}
              description={own ? t('accounts.users.ownAccount') : t('accounts.users.roleHint')}
              items={roles}
              selectedKey={role}
              onSelectionChange={setRole}
              isDisabled={own}
              errorMessage={errors.role}
              fullWidth
            />
            <Select
              label={t('accounts.users.detail.locale')}
              items={localeItems(t, user.locale)}
              selectedKey={locale}
              onSelectionChange={setLocale}
              errorMessage={errors.locale}
              fullWidth
            />
          </div>
        </>
      )}
    </FormDialog>
  );
}

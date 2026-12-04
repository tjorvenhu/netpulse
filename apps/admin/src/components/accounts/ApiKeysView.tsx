'use client';

import { Ban, Plus, RefreshCw } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';

import type { AdminAPIKey, ApiKeyListParams, CreatedAPIKey, Envelope } from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  Checkbox,
  CodeBlock,
  Combobox,
  DataTable,
  Dialog,
  FilterBar,
  IconButton,
  Input,
  PageHeader,
  Tag,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type SelectItem,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import { parseInteger, parseTime } from '@/components/work/forms';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import { Mark } from './parts';

const SCOPES = ['read', 'explore'] as const;

type KeyState = 'active' | 'revoked' | 'expired';

function stateOf(key: AdminAPIKey, now: number): KeyState {
  if (key.revoked_at) return 'revoked';
  if (key.expires_at && Date.parse(key.expires_at) <= now) return 'expired';
  return 'active';
}

/** Owners for a Combobox: active accounts found by name or email. */
function useOwnerSearch() {
  const api = useApiClient();
  return useCallback(
    async (query: string, signal: AbortSignal): Promise<SelectItem[]> => {
      const found = await api.admin.users.list(
        { q: query || undefined, status: ['active'], limit: 20 },
        { signal },
      );
      return found.data.map((user) => ({
        id: user.id,
        label: user.display_name ? `${user.display_name} (${user.email})` : user.email,
      }));
    },
    [api],
  );
}

/** The order of the server without ?sort=: newest keys first. */
const KEY_DEFAULT_SORT = { id: 'created_at', desc: true };

export interface ApiKeysViewProps {
  initial: Envelope<AdminAPIKey[]> | undefined;
}

/** API keys of all accounts: create (the key is shown once), replace, revoke. */
export function ApiKeysView({ initial }: ApiKeysViewProps) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const canWrite = useCan('apikeys.write');
  const searchOwners = useOwnerSearch();

  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const [owner, setOwner] = useState<string | null>(null);
  const state = filters.state?.[0];
  const params = useMemo(
    () => ({
      user: owner ?? undefined,
      revoked: state === undefined ? undefined : state === 'revoked',
    }),
    [owner, state],
  );
  const { table, list } = useListTable(
    'admin/api-keys',
    (client, request, signal) =>
      client.admin.apiKeys.list(
        {
          ...params,
          cursor: request.cursor,
          limit: request.limit,
          sort: request.sort as ApiKeyListParams['sort'],
        },
        { signal },
      ),
    { initial, params, defaultSort: KEY_DEFAULT_SORT },
  );
  const { reload } = list;

  const [creating, setCreating] = useState(false);
  const [secret, setSecret] = useState<CreatedAPIKey | null>(null);
  const [now] = useState(() => Date.now());

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'state',
        label: t('accounts.keys.filters.state'),
        multiple: false,
        options: (['active', 'revoked'] as const).map((id) => ({
          id,
          label: t(`accounts.keys.filterState.${id}`),
        })),
      },
    ],
    [t],
  );

  const columns = useMemo<DataTableColumn<AdminAPIKey>[]>(() => {
    const rotate = async (key: AdminAPIKey) => {
      const result = await act(() => api.admin.apiKeys.rotate(key.id), {
        confirm: {
          title: t('accounts.keys.rotateTitle', { name: key.name }),
          description: t('accounts.keys.rotateText'),
          confirmLabel: t('accounts.keys.rotate'),
          tone: 'danger',
        },
        success: t('accounts.keys.rotated'),
        failure: t('accounts.keys.failed'),
      });
      if (result.ok) {
        setSecret(result.envelope.data);
        reload();
      }
    };
    const revoke = async (key: AdminAPIKey) => {
      const result = await act(() => api.admin.apiKeys.revoke(key.id), {
        confirm: {
          title: t('accounts.keys.revokeTitle', { name: key.name }),
          description: t('accounts.keys.revokeText'),
          confirmLabel: t('accounts.keys.revoke'),
          tone: 'danger',
        },
        success: t('accounts.keys.revoked'),
        failure: t('accounts.keys.failed'),
      });
      if (result.ok) reload();
    };
    return [
      {
        id: 'name',
        sortable: true,
        header: t('accounts.keys.columns.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 200,
      },
      {
        id: 'prefix',
        sortable: true,
        header: t('accounts.keys.columns.prefix'),
        accessor: (row) => row.prefix,
        cell: (row) => `np_${row.prefix}_`,
        mono: true,
        width: 150,
      },
      {
        id: 'owner',
        sortable: true,
        sortKey: 'owner_email',
        header: t('accounts.keys.columns.owner'),
        accessor: (row) => row.owner_email,
        cell: (row) =>
          row.owner_email ?? <span className={workStyles.quiet}>{t('accounts.keys.noOwner')}</span>,
        width: 230,
      },
      {
        id: 'scopes',
        header: t('accounts.keys.columns.scopes'),
        accessor: (row) => row.scopes.join(' '),
        cell: (row) => (
          <span className={styles.tags}>
            {row.scopes.map((scope) => (
              <Tag key={scope} size="sm" mono>
                {scope}
              </Tag>
            ))}
          </span>
        ),
        width: 150,
      },
      {
        id: 'rate',
        sortable: true,
        sortKey: 'rate_limit_per_min',
        header: t('accounts.keys.columns.rate'),
        accessor: (row) => row.rate_limit_per_min,
        cell: (row) => <Value value={row.rate_limit_per_min} />,
        align: 'end',
        width: 120,
      },
      {
        id: 'last_used_at',
        sortable: true,
        header: t('accounts.keys.columns.lastUsed'),
        accessor: (row) => row.last_used_at,
        cell: (row) =>
          row.last_used_at ? (
            <TimeAgo at={row.last_used_at} />
          ) : (
            <span className={workStyles.quiet}>{t('accounts.never')}</span>
          ),
        width: 150,
      },
      {
        id: 'expires_at',
        sortable: true,
        header: t('accounts.keys.columns.expires'),
        accessor: (row) => row.expires_at,
        cell: (row) =>
          row.expires_at ? (
            <TimeAgo at={row.expires_at} />
          ) : (
            <span className={workStyles.quiet}>{t('accounts.keys.noExpiry')}</span>
          ),
        width: 140,
      },
      {
        id: 'state',
        header: t('accounts.keys.columns.state'),
        accessor: (row) => stateOf(row, now),
        cell: (row) => {
          const value = stateOf(row, now);
          return (
            <Mark
              kind={value === 'active' ? 'ok' : value === 'revoked' ? 'blocked' : 'pending'}
              label={t(`accounts.keys.state.${value}`)}
            />
          );
        },
        width: 130,
      },
      {
        id: 'created_at',
        sortable: true,
        header: t('accounts.keys.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        defaultHidden: true,
        width: 140,
      },
      ...(canWrite
        ? [
            {
              id: 'actions',
              header: t('work.actions'),
              hideable: false,
              resizable: false,
              width: 96,
              cell: (row: AdminAPIKey) => {
                const value = stateOf(row, now);
                if (value === 'revoked') return null;
                return (
                  <span className={workStyles.cellActions}>
                    <IconButton
                      label={
                        value === 'expired'
                          ? t('accounts.keys.expiredRotate')
                          : t('accounts.keys.rotate')
                      }
                      size="sm"
                      isDisabled={value === 'expired'}
                      onPress={() => void rotate(row)}
                    >
                      <RefreshCw />
                    </IconButton>
                    <IconButton
                      label={t('accounts.keys.revoke')}
                      size="sm"
                      onPress={() => void revoke(row)}
                    >
                      <Ban />
                    </IconButton>
                  </span>
                );
              },
            } satisfies DataTableColumn<AdminAPIKey>,
          ]
        : []),
    ];
  }, [t, act, api, reload, canWrite, now]);

  return (
    <>
      <PageHeader
        title={t('routes.apiKeys.title')}
        description={t('routes.apiKeys.description')}
        actions={
          canWrite ? (
            <Button variant="primary" iconStart={<Plus />} onPress={() => setCreating(true)}>
              {t('accounts.keys.create')}
            </Button>
          ) : null
        }
        demo={table.demo}
      />
      <DataTable
        {...table}
        aria-label={t('accounts.keys.list')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.api-keys"
        emptyTitle={t('accounts.keys.empty')}
        toolbar={
          <FilterBar filters={filterDefs} value={filters} onChange={setFilters}>
            <Combobox
              aria-label={t('accounts.keys.owner')}
              placeholder={t('accounts.keys.owner')}
              loadItems={searchOwners}
              selectedKey={owner}
              onSelectionChange={setOwner}
              size="sm"
            />
          </FilterBar>
        }
      />
      {canWrite ? (
        <CreateKeyDialog
          isOpen={creating}
          onOpenChange={setCreating}
          onCreated={(created) => {
            setSecret(created);
            reload();
          }}
        />
      ) : null}
      <SecretDialog created={secret} onClose={() => setSecret(null)} />
    </>
  );
}

interface CreateKeyDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (key: CreatedAPIKey) => void;
}

function CreateKeyDialog({ isOpen, onOpenChange, onCreated }: CreateKeyDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const searchOwners = useOwnerSearch();
  const [owner, setOwner] = useState<string | null>(null);
  const [name, setName] = useState('');
  const [scopes, setScopes] = useState<string[]>(['read']);
  const [rate, setRate] = useState('');
  const [expires, setExpires] = useState('');

  const rateValue = rate.trim() === '' ? 0 : parseInteger(rate, 1, 6000);
  const expiresValue = parseTime(expires);
  const [now] = useState(() => Date.now());
  const expiresPast = typeof expiresValue === 'string' && Date.parse(expiresValue) <= now;
  const valid =
    owner !== null &&
    name.trim() !== '' &&
    rateValue !== null &&
    expiresValue !== undefined &&
    !expiresPast;

  const submit = async () => {
    if (!owner || rateValue === null || expiresValue === undefined) return;
    const created = await api.admin.apiKeys.create({
      user_id: owner,
      name: name.trim(),
      scopes,
      rate_limit_per_min: rateValue,
      expires_at: expiresValue,
    });
    toast.ok(t('accounts.keys.created'));
    setName('');
    setRate('');
    setExpires('');
    onCreated(created.data);
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={t('accounts.keys.createTitle')}
      description={t('accounts.keys.createText')}
      submitLabel={t('accounts.keys.create')}
      onSubmit={submit}
      canSubmit={valid}
    >
      {(errors) => (
        <>
          <Combobox
            label={t('accounts.keys.owner')}
            description={t('accounts.keys.ownerHint')}
            loadItems={searchOwners}
            selectedKey={owner}
            onSelectionChange={setOwner}
            isRequired
            errorMessage={errors.user_id}
            fullWidth
          />
          <Input
            label={t('accounts.keys.name')}
            description={t('accounts.keys.nameHint')}
            value={name}
            onChange={setName}
            maxLength={80}
            isRequired
            errorMessage={errors.name}
          />
          <fieldset className={styles.choices}>
            <legend>{t('accounts.keys.scopes')}</legend>
            {SCOPES.map((scope) => (
              <Checkbox
                key={scope}
                isSelected={scopes.includes(scope)}
                onChange={(on) =>
                  setScopes((current) =>
                    on ? [...current, scope] : current.filter((entry) => entry !== scope),
                  )
                }
              >
                <span className="np-mono">{scope}</span> {t(`accounts.keys.scopeHint.${scope}`)}
              </Checkbox>
            ))}
          </fieldset>
          <p className={styles.fieldHint}>{errors.scopes ?? t('accounts.keys.scopesHint')}</p>
          <div className={workStyles.row}>
            <Input
              label={t('accounts.keys.rate')}
              description={t('accounts.keys.rateHint')}
              value={rate}
              onChange={setRate}
              inputMode="numeric"
              errorMessage={
                errors.rate_limit_per_min ??
                (rateValue === null ? t('work.invalidNumber', { min: 1, max: 6000 }) : undefined)
              }
            />
            <Input
              label={t('accounts.keys.expires')}
              description={t('accounts.keys.expiresHint')}
              value={expires}
              onChange={setExpires}
              mono
              errorMessage={
                errors.expires_at ??
                (expiresValue === undefined
                  ? t('work.invalidTime')
                  : expiresPast
                    ? t('accounts.keys.expiresPast')
                    : undefined)
              }
            />
          </div>
        </>
      )}
    </FormDialog>
  );
}

function SecretDialog({
  created,
  onClose,
}: {
  created: CreatedAPIKey | null;
  onClose: () => void;
}) {
  const t = useT();
  return (
    <Dialog
      isOpen={created !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={created ? t('accounts.keys.secretTitle', { name: created.name }) : ''}
      size="md"
      isDismissable={false}
      footer={
        <Button variant="primary" onPress={onClose}>
          {t('accounts.keys.secretDone')}
        </Button>
      }
    >
      {created ? (
        <div className={styles.secret}>
          <Banner tone="warn">{t('accounts.keys.secretText')}</Banner>
          <CodeBlock code={created.key} title={t('accounts.keys.secretLabel')} wrap />
        </div>
      ) : null}
    </Dialog>
  );
}

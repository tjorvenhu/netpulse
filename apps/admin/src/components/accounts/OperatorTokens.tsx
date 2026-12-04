'use client';

import { Ban, Plus } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  CreatedOperatorToken,
  Envelope,
  OperatorToken,
  OperatorTokenScope,
} from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  CodeBlock,
  DataTable,
  Dialog,
  IconButton,
  Input,
  RadioGroup,
  Section,
  Select,
  TimeAgo,
  useToast,
  type DataTableColumn,
} from '@netpulse/ui';

import { useSession } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import { mcpCommand, tokenState, writeScopeBlock } from './mcpTokens';
import { Mark } from './parts';

/** Length limit of a token name on the server. */
const NAME_MAX = 80;
/** Choices of the validity. The server takes 1 to 90 days and defaults to 30. */
const DAYS = ['7', '30', '90'] as const;
type Days = (typeof DAYS)[number];
const DEFAULT_DAYS: Days = '30';

export interface OperatorTokensProps {
  adminUrl: string;
  initial: Envelope<OperatorToken[]> | undefined;
}

/**
 * Access tokens of the signed-in operator for the MCP endpoint: list, create (read only by
 * default, or read and change; the token is shown once, with the command for Claude Code) and
 * revoke.
 */
export function OperatorTokens({ adminUrl, initial }: OperatorTokensProps) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const tokens = useQuery<OperatorToken[]>(
    'admin/operator-tokens',
    (client, signal) => client.admin.operatorTokens.list({ signal }),
    { fallbackData: initial },
  );
  const { reload } = tokens;
  const [creating, setCreating] = useState(false);
  const [secret, setSecret] = useState<CreatedOperatorToken | null>(null);
  const [now] = useState(() => Date.now());

  const columns = useMemo<DataTableColumn<OperatorToken>[]>(() => {
    const revoke = async (token: OperatorToken) => {
      const result = await act(() => api.admin.operatorTokens.revoke(token.id), {
        confirm: {
          title: t('security.tokens.revokeTitle', { name: token.name }),
          description: t('security.tokens.revokeText'),
          confirmLabel: t('security.tokens.revokeSubmit'),
          tone: 'danger',
        },
        success: t('security.tokens.revoked'),
        failure: t('security.tokens.failed'),
      });
      if (result.ok) void reload();
    };
    return [
      {
        id: 'name',
        header: t('security.tokens.columns.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 200,
      },
      {
        id: 'prefix',
        header: t('security.tokens.columns.prefix'),
        accessor: (row) => row.prefix,
        cell: (row) => `npo_${row.prefix}_`,
        mono: true,
        width: 150,
      },
      {
        id: 'scope',
        header: t('security.tokens.columns.scope'),
        accessor: (row) => row.scope,
        cell: (row) => (
          <Mark
            kind={row.scope === 'write' ? 'warn' : 'info'}
            label={t(`security.tokens.scope.${row.scope}`)}
          />
        ),
        width: 160,
      },
      {
        id: 'created_at',
        header: t('security.tokens.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
      },
      {
        id: 'last_used_at',
        header: t('security.tokens.columns.lastUsed'),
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
        header: t('security.tokens.columns.expires'),
        accessor: (row) => row.expires_at,
        cell: (row) => <TimeAgo at={row.expires_at} />,
        width: 140,
      },
      {
        id: 'state',
        header: t('security.tokens.columns.state'),
        accessor: (row) => tokenState(row, now),
        cell: (row) => {
          const value = tokenState(row, now);
          return (
            <Mark
              kind={value === 'active' ? 'ok' : value === 'revoked' ? 'blocked' : 'pending'}
              label={t(`security.tokens.state.${value}`)}
            />
          );
        },
        width: 130,
      },
      {
        id: 'actions',
        header: t('work.actions'),
        hideable: false,
        resizable: false,
        width: 72,
        cell: (row) =>
          tokenState(row, now) === 'active' ? (
            <span className={workStyles.cellActions}>
              <IconButton
                label={t('security.tokens.revoke', { name: row.name })}
                size="sm"
                onPress={() => void revoke(row)}
              >
                <Ban />
              </IconButton>
            </span>
          ) : null,
      },
    ];
  }, [t, act, api, reload, now]);

  return (
    <Section
      title={t('security.tokens.title')}
      description={t('security.tokens.text')}
      aside={
        <Button variant="primary" iconStart={<Plus />} onPress={() => setCreating(true)}>
          {t('security.tokens.create')}
        </Button>
      }
    >
      <DataTable
        aria-label={t('security.tokens.title')}
        columns={columns}
        rows={tokens.data ?? []}
        getRowId={(row) => row.id}
        loading={tokens.isLoading}
        error={tokens.data ? null : (tokens.error?.problem ?? null)}
        onRetry={() => void reload()}
        storageKey="admin.security.operator-tokens"
        emptyTitle={t('security.tokens.empty')}
        emptyDescription={t('security.tokens.emptyText')}
        demo={tokens.meta?.demo}
        hideToolbar
      />
      <CreateTokenDialog
        isOpen={creating}
        onOpenChange={setCreating}
        onCreated={(created) => {
          setSecret(created);
          void reload();
        }}
      />
      <TokenDialog created={secret} adminUrl={adminUrl} onClose={() => setSecret(null)} />
    </Section>
  );
}

interface CreateTokenDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (token: CreatedOperatorToken) => void;
}

function CreateTokenDialog({ isOpen, onOpenChange, onCreated }: CreateTokenDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [name, setName] = useState('');
  const [days, setDays] = useState<Days>(DEFAULT_DAYS);
  const [scope, setScope] = useState<OperatorTokenScope>('read');
  const session = useSession();
  const blocked = writeScopeBlock(session);
  const trimmed = name.trim();

  const submit = async () => {
    const created = await api.admin.operatorTokens.create({
      name: trimmed,
      expires_in_days: Number(days),
      scope,
    });
    toast.ok(t('security.tokens.created'));
    setName('');
    setDays(DEFAULT_DAYS);
    setScope('read');
    onCreated(created.data);
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={t('security.tokens.createTitle')}
      description={t('security.tokens.createText')}
      submitLabel={t('security.tokens.create')}
      onSubmit={submit}
      canSubmit={trimmed !== ''}
    >
      {(errors) => (
        <>
          <Input
            label={t('security.tokens.name')}
            description={t('security.tokens.nameHint')}
            value={name}
            onChange={setName}
            maxLength={NAME_MAX}
            isRequired
            errorMessage={errors.name}
          />
          <Select<Days>
            label={t('security.tokens.validity')}
            description={t('security.tokens.validityHint')}
            items={DAYS.map((id) => ({
              id,
              label: t('security.tokens.days', { count: Number(id) }),
            }))}
            selectedKey={days}
            onSelectionChange={setDays}
            isRequired
            errorMessage={errors.expires_in_days}
          />
          <RadioGroup<OperatorTokenScope>
            label={t('security.tokens.scopeLabel')}
            options={[
              {
                id: 'read',
                label: t('security.tokens.scope.read'),
                description: t('security.tokens.scopeReadHint'),
              },
              {
                id: 'write',
                label: t('security.tokens.scope.write'),
                description:
                  blocked === 'role'
                    ? t('security.tokens.scopeWriteDenied')
                    : blocked === 'mfa'
                      ? t('security.tokens.scopeWriteNoMfa')
                      : t('security.tokens.scopeWriteHint'),
                disabled: blocked !== null,
              },
            ]}
            value={scope}
            onChange={setScope}
            errorMessage={errors.scope}
          />
          {scope === 'write' ? (
            <Banner tone="warn">{t('security.tokens.writeWarning')}</Banner>
          ) : null}
        </>
      )}
    </FormDialog>
  );
}

function TokenDialog({
  created,
  adminUrl,
  onClose,
}: {
  created: CreatedOperatorToken | null;
  adminUrl: string;
  onClose: () => void;
}) {
  const t = useT();
  return (
    <Dialog
      isOpen={created !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={created ? t('security.tokens.secretTitle', { name: created.name }) : ''}
      size="md"
      isDismissable={false}
      footer={
        <Button variant="primary" onPress={onClose}>
          {t('security.tokens.secretDone')}
        </Button>
      }
    >
      {created ? (
        <div className={styles.secret}>
          <Banner tone="warn">{t('security.tokens.secretText')}</Banner>
          <CodeBlock code={created.token} title={t('security.tokens.secretLabel')} wrap />
          <p className={styles.fieldHint}>{t('security.tokens.commandText')}</p>
          <CodeBlock
            code={mcpCommand(adminUrl, created.token)}
            title={t('security.tokens.commandLabel')}
            wrap
          />
        </div>
      ) : null}
    </Dialog>
  );
}

'use client';

import { Ban, Plus } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  EnrollmentToken,
  EnrollmentTokenCreated,
  EnrollmentTokenListParams,
  Envelope,
} from '@netpulse/api-client';
import { useApiClient, useListTable } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  Checkbox,
  CodeBlock,
  DataTable,
  Dialog,
  FilterBar,
  Input,
  Section,
  Select,
  StatusMark,
  Switch,
  Tag,
  TimeAgo,
  type DataTableColumn,
  type FilterDefinition,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import { FormCheck, FormDialog, type FieldErrors } from '@/components/ops/FormDialog';
import { fromLocalInput, splitList } from '@/components/ops/form';
import styles from '@/components/ops/ops.module.css';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { TOKEN_PAGE_SIZE } from './limits';

const STATES = ['active', 'expired', 'exhausted', 'revoked'] as const;
type TokenState = (typeof STATES)[number];
const STATE_MARK = {
  active: 'operational',
  expired: 'unknown',
  exhausted: 'degraded',
  revoked: 'outage',
} as const;
type Ownership = 'platform' | 'community' | 'enterprise';
const OWNERSHIPS: Ownership[] = ['platform', 'community', 'enterprise'];

function isState(value: string): value is TokenState {
  return (STATES as readonly string[]).includes(value);
}

function isOwnership(value: string): value is Ownership {
  return (OWNERSHIPS as string[]).includes(value);
}

export function TokensSection({ initial }: { initial: Envelope<EnrollmentToken[]> | undefined }) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('enrollment.write');
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const params = useMemo(() => ({ state: filters.state as TokenState[] | undefined }), [filters]);
  const { table, list } = useListTable(
    'admin/enrollment-tokens',
    (client, request, signal) =>
      client.admin.enrollmentTokens.list(
        { ...params, ...request, sort: request.sort as EnrollmentTokenListParams['sort'] },
        { signal },
      ),
    { initial, params, pageSize: TOKEN_PAGE_SIZE, defaultSort: { id: 'created_at', desc: true } },
  );

  const [creating, setCreating] = useState<number | null>(null);
  const [secret, setSecret] = useState<EnrollmentTokenCreated | null>(null);
  const [revoking, setRevoking] = useState<EnrollmentToken | null>(null);

  const columns = useMemo<DataTableColumn<EnrollmentToken>[]>(() => {
    const out: DataTableColumn<EnrollmentToken>[] = [
      {
        id: 'label',
        sortable: true,
        header: t('opsNodes.tokens.label'),
        accessor: (row) => row.label,
        hideable: false,
        width: 220,
      },
      {
        id: 'state',
        sortable: true,
        header: t('opsNodes.tokens.state'),
        accessor: (row) => row.state,
        cell: (row) =>
          isState(row.state) ? (
            <span className={styles.actions}>
              <StatusMark state={STATE_MARK[row.state]} size="sm" />
              {t(`opsNodes.tokens.states.${row.state}`)}
            </span>
          ) : (
            row.state
          ),
        width: 130,
      },
      {
        id: 'ownership',
        header: t('opsNodes.tokens.ownership'),
        accessor: (row) => row.ownership,
        cell: (row) =>
          isOwnership(row.ownership) ? t(`state.ownership.${row.ownership}`) : row.ownership,
        width: 120,
      },
      {
        id: 'anchor',
        header: t('opsNodes.tokens.anchor'),
        accessor: (row) => (row.is_anchor ? 1 : 0),
        cell: (row) => (row.is_anchor ? t('opsNodes.yes') : t('opsNodes.no')),
        width: 90,
      },
      {
        id: 'auto',
        header: t('opsNodes.tokens.autoApprove'),
        accessor: (row) => (row.auto_approve ? 1 : 0),
        cell: (row) => (row.auto_approve ? t('opsNodes.yes') : t('opsNodes.no')),
        width: 130,
      },
      {
        id: 'tags',
        header: t('opsNodes.tokens.tags'),
        accessor: (row) => row.default_tags.join(' '),
        cell: (row) =>
          row.default_tags.length === 0 ? (
            <span className={styles.quiet}>{t('common.none')}</span>
          ) : (
            <span className={styles.tags}>
              {row.default_tags.map((tag) => (
                <Tag key={tag} size="sm" mono>
                  {tag}
                </Tag>
              ))}
            </span>
          ),
        width: 180,
      },
      {
        id: 'uses',
        sortable: true,
        header: t('opsNodes.tokens.uses'),
        accessor: (row) => row.uses,
        cell: (row) =>
          row.max_uses === null
            ? `${row.uses} (${t('opsNodes.tokens.unlimited')})`
            : t('opsNodes.tokens.usesOf', { uses: row.uses, max: row.max_uses }),
        align: 'end',
        width: 150,
      },
      {
        id: 'expires_at',
        sortable: true,
        header: t('opsNodes.tokens.expires'),
        accessor: (row) => row.expires_at,
        cell: (row) => <TimeAgo at={row.expires_at} emptyLabel={t('opsNodes.tokens.never')} />,
        width: 140,
      },
      {
        id: 'created_by',
        header: t('opsNodes.tokens.createdBy'),
        accessor: (row) => row.created_by,
        cell: (row) => row.created_by ?? <span className={styles.quiet}>{t('common.none')}</span>,
        width: 200,
        defaultHidden: true,
      },
      {
        id: 'created_at',
        sortable: true,
        header: t('opsNodes.tokens.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
      },
    ];
    if (canWrite) {
      out.push({
        id: 'actions',
        header: '',
        accessor: () => null,
        cell: (row) =>
          row.state === 'revoked' ? null : (
            <Button size="sm" variant="ghost" iconStart={<Ban />} onPress={() => setRevoking(row)}>
              {t('opsNodes.tokens.revoke')}
            </Button>
          ),
        hideable: false,
        width: 140,
      });
    }
    return out;
  }, [t, canWrite]);

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'state',
        label: t('opsNodes.tokens.state'),
        options: STATES.map((state) => ({
          id: state,
          label: t(`opsNodes.tokens.states.${state}`),
        })),
      },
    ],
    [t],
  );

  return (
    <Section
      title={t('opsNodes.tokens.title')}
      description={t('opsNodes.tokens.text')}
      aside={
        canWrite ? (
          <Button
            size="sm"
            variant="primary"
            iconStart={<Plus />}
            onPress={() => setCreating(Date.now())}
          >
            {t('opsNodes.tokens.create')}
          </Button>
        ) : undefined
      }
    >
      <DataTable
        {...table}
        aria-label={t('opsNodes.tokens.tableLabel')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.enrollment-tokens"
        toolbar={<FilterBar filters={filterDefs} value={filters} onChange={setFilters} />}
        emptyTitle={t('opsNodes.tokens.emptyTitle')}
        emptyDescription={t('opsNodes.tokens.emptyText')}
      />

      {creating !== null ? (
        <TokenForm
          key={creating}
          onClose={() => setCreating(null)}
          onCreated={(created) => {
            setSecret(created);
            list.reload();
          }}
        />
      ) : null}

      <Dialog
        isOpen={secret !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setSecret(null);
        }}
        title={t('opsNodes.tokens.secretTitle')}
        size="md"
        isDismissable={false}
        footer={(close) => (
          <Button variant="primary" onPress={close}>
            {t('common.close')}
          </Button>
        )}
      >
        {secret ? (
          <div className={styles.form}>
            <Banner tone="warn">{t('opsNodes.tokens.secretText')}</Banner>
            <CodeBlock code={secret.token} title={secret.label} wrap />
          </div>
        ) : null}
      </Dialog>

      <ActionDialog
        isOpen={revoking !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setRevoking(null);
        }}
        title={t('opsNodes.tokens.revokeTitle', { label: revoking?.label ?? '' })}
        description={t('opsNodes.tokens.revokeText')}
        confirmLabel={t('opsNodes.tokens.revoke')}
        tone="danger"
        onConfirm={async () => {
          if (!revoking) return;
          await api.admin.enrollmentTokens.revoke(revoking.id);
          list.reload();
        }}
        successMessage={t('opsNodes.tokens.revoked')}
      />
    </Section>
  );
}

function TokenForm({
  onClose,
  onCreated,
}: {
  onClose: () => void;
  onCreated: (token: EnrollmentTokenCreated) => void;
}) {
  const t = useT();
  const api = useApiClient();
  const [label, setLabel] = useState('');
  const [ownership, setOwnership] = useState<Ownership>('platform');
  const [anchor, setAnchor] = useState(false);
  const [autoApprove, setAutoApprove] = useState(true);
  const [tags, setTags] = useState('');
  const [maxUses, setMaxUses] = useState('');
  const [expires, setExpires] = useState('');
  const [errors, setErrors] = useState<FieldErrors>({});

  const submit = async () => {
    const check: FieldErrors = {};
    if (label.trim() === '') check.label = t('opsNodes.tokens.labelRequired');
    let max: number | null = null;
    if (maxUses.trim() !== '') {
      max = Number(maxUses.trim());
      if (!/^\d+$/.test(maxUses.trim()) || max < 1 || max > 100_000)
        check.max_uses = t('opsNodes.tokens.maxUsesInvalid');
    }
    const expiresAt = fromLocalInput(expires);
    if (expires.trim() !== '' && (expiresAt === null || Date.parse(expiresAt) <= Date.now())) {
      check.expires_at = t('opsNodes.tokens.expiresInvalid');
    }
    if (Object.keys(check).length > 0) throw new FormCheck(check);
    const created = await api.admin.enrollmentTokens.create({
      label: label.trim(),
      ownership,
      is_anchor: ownership === 'platform' && anchor,
      auto_approve: autoApprove,
      default_tags: splitList(tags),
      max_uses: max,
      expires_at: expiresAt,
      owner_user_id: null,
    });
    onCreated(created.data);
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(isOpen) => {
        if (!isOpen) onClose();
      }}
      title={t('opsNodes.tokens.createTitle')}
      submitLabel={t('common.create')}
      onSubmit={submit}
      onFieldErrors={setErrors}
    >
      <div className={styles.grid}>
        <Input
          label={t('opsNodes.tokens.labelLabel')}
          value={label}
          onChange={setLabel}
          maxLength={100}
          isRequired
          autoFocus
          errorMessage={errors.label}
        />
        <Select<Ownership>
          label={t('opsNodes.tokens.ownershipLabel')}
          items={OWNERSHIPS.map((value) => ({ id: value, label: t(`state.ownership.${value}`) }))}
          selectedKey={ownership}
          onSelectionChange={setOwnership}
          errorMessage={errors.ownership}
          fullWidth
        />
        <Input
          label={t('opsNodes.tokens.tagsLabel')}
          description={t('opsNodes.tokens.tagsHint')}
          value={tags}
          onChange={setTags}
          mono
          errorMessage={errors.default_tags}
        />
        <Input
          label={t('opsNodes.tokens.maxUsesLabel')}
          description={t('opsNodes.tokens.maxUsesHint')}
          value={maxUses}
          onChange={setMaxUses}
          inputMode="numeric"
          mono
          errorMessage={errors.max_uses}
        />
        <Input
          label={t('opsNodes.tokens.expiresLabel')}
          description={t('opsNodes.tokens.expiresHint')}
          type="datetime-local"
          value={expires}
          onChange={setExpires}
          errorMessage={errors.expires_at}
        />
      </div>
      <Switch isSelected={autoApprove} onChange={setAutoApprove}>
        {t('opsNodes.tokens.autoApproveLabel')}
      </Switch>
      <Checkbox
        isSelected={ownership === 'platform' && anchor}
        onChange={setAnchor}
        isDisabled={ownership !== 'platform'}
      >
        {t('opsNodes.tokens.anchorLabel')} ({t('opsNodes.tokens.anchorHint')})
      </Checkbox>
      {errors.is_anchor ? <Banner tone="crit">{errors.is_anchor}</Banner> : null}
    </FormDialog>
  );
}

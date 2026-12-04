'use client';

import { Check, X } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  EnrollmentToken,
  Envelope,
  PendingAccount,
  PendingNode,
  RegistrationListParams,
  Registrations,
} from '@netpulse/api-client';
import { toSortParam, useApiClient, useQuery } from '@netpulse/api-client/react';
import {
  AsnLabel,
  Button,
  CountryLabel,
  DataTable,
  ErrorState,
  Link,
  PageHeader,
  Section,
  TimeAgo,
  type DataTableColumn,
  type DataTableSort,
} from '@netpulse/ui';

import { ActionDialog } from '@/components/ops/ActionDialog';
import styles from '@/components/ops/ops.module.css';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { REGISTRATION_LIMIT } from './limits';
import { TokensSection } from './TokensSection';

const NO_IDS: string[] = [];
/** The order of the server without ?sort=: newest registrations first. */
const DEFAULT_SORT: DataTableSort = { id: 'registered_at', desc: true };
const CLAIMS = ['none', 'open', 'claimed', 'expired'] as const;

type Pending = { kind: 'approve'; ids: string[]; name: string } | { kind: 'reject'; ids: string[]; name: string };

export interface RegistrationsViewProps {
  initial: Envelope<Registrations> | undefined;
  tokens: Envelope<EnrollmentToken[]> | undefined;
}

export function RegistrationsView({ initial, tokens }: RegistrationsViewProps) {
  const t = useT();
  const api = useApiClient();
  const canWrite = useCan('nodes.write');
  const canTokens = useCan('enrollment.read');

  const [sort, setSort] = useState<DataTableSort | null>(DEFAULT_SORT);
  const sortParam = toSortParam(sort) as RegistrationListParams['sort'];
  // The page from the server is in the default order: it seeds only that key.
  const isDefaultSort = sortParam === undefined || sortParam === toSortParam(DEFAULT_SORT);
  const { data, envelope, error, isLoading, reload } = useQuery(
    isDefaultSort ? 'admin/registrations' : `admin/registrations?sort=${sortParam}`,
    (client, signal) =>
      client.admin.registrations({ limit: REGISTRATION_LIMIT, sort: sortParam }, { signal }),
    { fallbackData: isDefaultSort ? initial : undefined, refreshInterval: 60_000 },
  );
  const nodes = data?.nodes ?? [];
  const accounts = data?.accounts ?? [];

  const [selected, setSelected] = useState<string[]>(NO_IDS);
  const [pending, setPending] = useState<Pending | null>(null);

  const nodeColumns = useMemo<DataTableColumn<PendingNode>[]>(() => {
    const columns: DataTableColumn<PendingNode>[] = [
      {
        id: 'name',
        sortable: true,
        header: t('opsNodes.registrations.name'),
        accessor: (row) => row.name,
        cell: (row) => (
          <Link href={`/nodes/${encodeURIComponent(row.id)}`} variant="quiet" mono>
            {row.name}
          </Link>
        ),
        hideable: false,
        width: 220,
      },
      {
        id: 'ownership',
        sortable: true,
        header: t('opsNodes.registrations.ownership'),
        accessor: (row) => row.ownership,
        cell: (row) =>
          row.ownership === 'platform' || row.ownership === 'community' || row.ownership === 'enterprise'
            ? t(`state.ownership.${row.ownership}`)
            : row.ownership,
        width: 120,
      },
      {
        id: 'owner',
        header: t('opsNodes.registrations.owner'),
        accessor: (row) => row.owner_email,
        cell: (row) => row.owner_email ?? <span className={styles.quiet}>{t('common.none')}</span>,
        width: 220,
      },
      {
        id: 'country',
        sortable: true,
        header: t('opsNodes.registrations.country'),
        accessor: (row) => row.country,
        cell: (row) => <CountryLabel code={row.country} />,
        width: 160,
      },
      {
        id: 'asn',
        sortable: true,
        header: t('opsNodes.registrations.network'),
        accessor: (row) => row.asn,
        cell: (row) => <AsnLabel asn={row.asn} name={row.as_name} />,
        width: 220,
      },
      { id: 'type', sortable: true, sortKey: 'network_type', header: t('opsNodes.registrations.type'), accessor: (row) => row.network_type, mono: true, width: 80 },
      { id: 'version', sortable: true, sortKey: 'agent_version', header: t('opsNodes.registrations.version'), accessor: (row) => row.agent_version, mono: true, width: 100 },
      {
        id: 'token',
        header: t('opsNodes.registrations.token'),
        accessor: (row) => row.enrollment_token_label,
        cell: (row) => row.enrollment_token_label ?? <span className={styles.quiet}>{t('opsNodes.registrations.noToken')}</span>,
        width: 180,
      },
      {
        id: 'claim',
        header: t('opsNodes.registrations.claim'),
        accessor: (row) => row.claim_state,
        cell: (row) =>
          (CLAIMS as readonly string[]).includes(row.claim_state)
            ? t(`opsNodes.registrations.claims.${row.claim_state as (typeof CLAIMS)[number]}`)
            : row.claim_state,
        width: 110,
      },
      {
        id: 'registered_at',
        sortable: true,
        header: t('opsNodes.registrations.registered'),
        accessor: (row) => row.registered_at,
        cell: (row) => <TimeAgo at={row.registered_at} />,
        width: 140,
      },
    ];
    if (canWrite) {
      columns.push({
        id: 'actions',
        header: '',
        accessor: () => null,
        cell: (row) => (
          <span className={styles.actions}>
            <Button
              size="sm"
              variant="ghost"
              iconStart={<Check />}
              onPress={() => setPending({ kind: 'approve', ids: [row.id], name: row.name })}
            >
              {t('opsNodes.registrations.approve')}
            </Button>
            <Button size="sm" variant="ghost" iconStart={<X />} onPress={() => setPending({ kind: 'reject', ids: [row.id], name: row.name })}>
              {t('opsNodes.registrations.reject')}
            </Button>
          </span>
        ),
        hideable: false,
        width: 220,
      });
    }
    return columns;
  }, [t, canWrite]);

  const accountColumns = useMemo<DataTableColumn<PendingAccount>[]>(
    () => [
      { id: 'display_name', header: t('opsNodes.registrations.accountName'), accessor: (row) => row.display_name, width: 220 },
      { id: 'email', header: t('opsNodes.registrations.email'), accessor: (row) => row.email, mono: true, width: 280 },
      {
        id: 'created_at',
        header: t('opsNodes.registrations.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 160,
      },
    ],
    [t],
  );

  const confirm = async (reason: string) => {
    if (!pending) return;
    if (pending.kind === 'approve') {
      if (pending.ids.length === 1) {
        await api.admin.nodes.action(pending.ids[0] ?? '', { action: 'approve' });
      } else {
        await api.admin.nodes.bulk({ ids: pending.ids, action: { action: 'approve' } });
      }
      setSelected(NO_IDS);
    } else {
      await api.admin.nodes.action(pending.ids[0] ?? '', { action: 'revoke', reason });
    }
    void reload();
  };

  const total = envelope?.page?.total ?? nodes.length;

  return (
    <>
      <PageHeader title={t('routes.registrations.title')} description={t('routes.registrations.description')} demo={envelope?.meta.demo} />

      <Section title={t('opsNodes.registrations.nodes')} count={total} description={t('opsNodes.registrations.nodesText')}>
        {error && !data ? (
          <ErrorState problem={error.problem} />
        ) : (
          <DataTable
            rows={nodes}
            loading={isLoading && !data}
            columns={nodeColumns}
            getRowId={(row) => row.id}
            aria-label={t('opsNodes.registrations.nodesLabel')}
            storageKey="admin.registrations"
            sort={sort}
            onSortChange={setSort}
            manualSorting
            selectable={canWrite}
            selectedIds={selected}
            onSelectionChange={setSelected}
            bulkActions={
              canWrite
                ? (ids) => (
                    <Button
                      size="sm"
                      variant="ghost"
                      iconStart={<Check />}
                      onPress={() => setPending({ kind: 'approve', ids, name: '' })}
                    >
                      {t('opsNodes.registrations.approveSelected')}
                    </Button>
                  )
                : undefined
            }
            hideToolbar={!canWrite}
            emptyTitle={t('opsNodes.registrations.emptyNodes')}
            demo={envelope?.meta.demo}
          />
        )}
      </Section>

      <Section title={t('opsNodes.registrations.accounts')} count={accounts.length} description={t('opsNodes.registrations.accountsText')}>
        <DataTable
          rows={accounts}
          loading={isLoading && !data}
          columns={accountColumns}
          getRowId={(row) => row.id}
          aria-label={t('opsNodes.registrations.accountsLabel')}
          hideToolbar
          emptyTitle={t('opsNodes.registrations.emptyAccounts')}
        />
      </Section>

      {canTokens ? (
        <TokensSection initial={tokens} />
      ) : (
        <Section title={t('opsNodes.tokens.title')}>
          <p className={styles.hint}>{t('opsNodes.tokens.noRead')}</p>
        </Section>
      )}

      <ActionDialog
        isOpen={pending !== null}
        onOpenChange={(isOpen) => {
          if (!isOpen) setPending(null);
        }}
        title={
          pending?.kind === 'reject'
            ? t('opsNodes.registrations.rejectTitle', { name: pending.name })
            : pending && pending.ids.length > 1
              ? t('opsNodes.registrations.bulkApproveTitle', { count: pending.ids.length })
              : t('opsNodes.actions.approveTitle', { name: pending?.name ?? '' })
        }
        description={
          pending?.kind === 'reject'
            ? t('opsNodes.registrations.rejectText')
            : pending && pending.ids.length > 1
              ? t('opsNodes.registrations.bulkApproveText')
              : t('opsNodes.actions.approveText')
        }
        confirmLabel={pending?.kind === 'reject' ? t('opsNodes.registrations.reject') : t('opsNodes.registrations.approve')}
        tone={pending?.kind === 'reject' ? 'danger' : 'default'}
        reason={
          pending?.kind === 'reject'
            ? { label: t('ops.kit.reasonRequired'), required: true, min: 1, max: 200 }
            : undefined
        }
        onConfirm={confirm}
        successMessage={
          pending?.kind === 'reject'
            ? t('opsNodes.registrations.rejected')
            : t('opsNodes.registrations.approved', { count: pending?.ids.length ?? 0 })
        }
      />
    </>
  );
}

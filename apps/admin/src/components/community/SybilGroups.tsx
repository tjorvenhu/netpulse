'use client';

import { ShieldAlert } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import { toApiError, type NodeStatus, type SybilEvidence, type SybilGroup, type SybilMember } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Button,
  ConfirmDialog,
  CountryLabel,
  DataTable,
  EmptyState,
  Link,
  NodeStatusText,
  Panel,
  Section,
  Tag,
  TimeAgo,
  useToast,
  type DataTableColumn,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';
import { useCan } from '@/components/shell/session';

import styles from './community.module.css';

/** Members that an operator can still quarantine. */
function quarantinable(group: SybilGroup): SybilMember[] {
  return group.members.filter((member) => !['quarantined', 'revoked', 'retired'].includes(member.status));
}

export interface SybilGroupsProps {
  groups: SybilGroup[];
  demo?: boolean | undefined;
}

/**
 * The groups the trust engine flagged in its last run (docs/trust.md, "Sybil indicators"):
 * members, the evidence per indicator, and the node actions that already exist.
 */
export function SybilGroups({ groups, demo }: SybilGroupsProps) {
  const t = useT();

  return (
    <Section
      level={3}
      title={t('community.trust.groups')}
      count={groups.length}
      description={t('community.trust.groupsDescription')}
    >
      {groups.length > 0 ? (
        <div className="np-stack">
          {groups.map((group) => (
            <GroupPanel key={group.id} group={group} demo={demo} />
          ))}
        </div>
      ) : (
        <EmptyState compact title={t('community.trust.noGroups')} />
      )}
    </Section>
  );
}

function GroupPanel({ group, demo }: { group: SybilGroup; demo?: boolean | undefined }) {
  const t = useT();
  const shared = useSharedT();
  const fmt = useFormatters();
  const api = useApiClient();
  const router = useRouter();
  const toast = useToast();
  const canWrite = useCan('nodes.write');
  const [open, setOpen] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const names = useMemo(() => new Map(group.members.map((member) => [member.id, member.name])), [group.members]);
  const pending = quarantinable(group);

  const columns = useMemo<DataTableColumn<SybilMember>[]>(
    () => [
      {
        id: 'name',
        header: t('community.trust.node'),
        cell: (row) => (
          <Link href={`/nodes/${row.id}`} variant="quiet" mono>
            {row.name}
          </Link>
        ),
        width: 200,
      },
      {
        id: 'level',
        header: t('community.trust.level'),
        accessor: (row) => shared.dynamic(`state.trust.${row.trust_level}`, undefined, row.trust_level),
        width: 130,
      },
      { id: 'status', header: t('community.trust.status'), cell: (row) => <NodeStatusText status={row.status as NodeStatus} />, width: 140 },
      { id: 'score', header: t('community.trust.score'), accessor: (row) => fmt.number(row.trust_score, { maximumFractionDigits: 1 }), align: 'end', width: 80 },
      {
        id: 'ownership',
        header: t('community.trust.ownership'),
        accessor: (row) => shared.dynamic(`state.ownership.${row.ownership}`, undefined, row.ownership),
        width: 120,
      },
      { id: 'network', header: t('community.trust.network'), cell: (row) => <AsnLabel asn={row.asn} name={null} />, width: 150 },
      { id: 'country', header: t('community.trust.country'), cell: (row) => <CountryLabel code={row.country} />, width: 160 },
    ],
    [t, shared, fmt],
  );

  const quarantine = async () => {
    setError(null);
    try {
      const envelope = await api.admin.nodes.bulk({
        ids: pending.map((member) => member.id),
        action: { action: 'quarantine', reason: t('community.trust.quarantineReason', { indicators: group.indicators.join(', ') }) },
      });
      toast.ok(t('community.trust.quarantined', { count: envelope.data.applied }));
      router.refresh();
    } catch (failure) {
      const problem = toApiError(failure).problem;
      setError(problem.detail || t('community.trust.quarantineFailed'));
      throw failure;
    }
  };

  const flagLabel = group.flag === 'hard' ? t('community.trust.flagHard') : t('community.trust.flagSoft');

  return (
    <Panel
      demo={demo}
      title={
        <span className={styles.line}>
          <Tag tone={group.flag === 'hard' ? 'crit' : 'warn'}>
            <ShieldAlert aria-hidden size={14} /> {flagLabel}
          </Tag>
          <span>{t('community.trust.groupTitle', { count: group.members.length, score: fmt.number(group.score, { maximumFractionDigits: 1 }) })}</span>
        </span>
      }
      aside={
        <span className={styles.note}>
          {t('community.trust.evaluated')} <TimeAgo at={group.evaluated_at} />
        </span>
      }
      footer={
        canWrite && pending.length > 0 ? (
          <div className={styles.headActions}>
            <Button
              variant="danger"
              size="sm"
              onPress={() => {
                setError(null);
                setOpen(true);
              }}
            >
              {t('community.trust.quarantine', { count: pending.length })}
            </Button>
          </div>
        ) : undefined
      }
    >
      <div className="np-stack">
        <p className={styles.note}>{group.flag === 'hard' ? t('community.trust.hardEffect') : t('community.trust.softEffect')}</p>
        <ul className={styles.flags}>
          {group.evidence.map((item, index) => (
            <li key={`${item.indicator}-${index}`} className={styles.flag}>
              <Tag mono size="sm">
                {item.indicator}
              </Tag>
              <strong>{t.dynamic(`community.trust.indicator.${item.indicator}`, undefined, item.indicator)}</strong>
              <EvidenceText item={item} names={names} />
            </li>
          ))}
        </ul>
        <DataTable
          columns={columns}
          rows={group.members}
          getRowId={(row) => row.id}
          aria-label={t('community.trust.membersLabel')}
          hideToolbar
          demo={demo}
        />
      </div>
      {canWrite ? (
        <ConfirmDialog
          isOpen={open}
          onOpenChange={setOpen}
          title={t('community.trust.quarantineTitle', { count: pending.length })}
          description={t('community.trust.quarantineText')}
          confirmLabel={t('community.trust.quarantineConfirm')}
          tone="danger"
          onConfirm={quarantine}
          errorMessage={error ?? undefined}
        />
      ) : null}
    </Panel>
  );
}

function EvidenceText({ item, names }: { item: SybilEvidence; names: Map<string, string> }) {
  const t = useT();
  const fmt = useFormatters();
  const count = item.members.length;
  const range = item.from && item.to ? { from: fmt.stamp(item.from), to: fmt.stamp(item.to) } : null;
  const shortPrint = item.fingerprint ? item.fingerprint.slice(0, 12) : '';

  switch (item.indicator) {
    case 'I1':
      return <span>{t('community.trust.evidence.prefix', { count, prefix: item.prefix ?? '' })}</span>;
    case 'I2':
      return (
        <span>
          {range
            ? t('community.trust.evidence.burst', { count, asn: item.asn ?? 0, ...range })
            : t('community.trust.evidence.members', { count })}
        </span>
      );
    case 'I3':
      if (item.asn !== null && range) return <span>{t('community.trust.evidence.syncAsn', { count, asn: item.asn, ...range })}</span>;
      if (range) return <span>{t('community.trust.evidence.syncPrint', { count, print: shortPrint, ...range })}</span>;
      return <span>{t('community.trust.evidence.members', { count })}</span>;
    case 'I4':
      return <span>{t('community.trust.evidence.print', { count, print: shortPrint })}</span>;
    case 'I5':
      return (
        <ul className={styles.flags}>
          {item.pairs.map((pair) => {
            const a = names.get(pair.a) ?? pair.a;
            const b = names.get(pair.b) ?? pair.b;
            const parts: string[] = [];
            if (pair.offline_periods > 0 && pair.offline_jaccard !== null) {
              parts.push(
                t('community.trust.evidence.offline', { periods: pair.offline_periods, share: fmt.number(pair.offline_jaccard, { maximumFractionDigits: 2 }) }),
              );
            }
            if (pair.start_occasions > 0) parts.push(t('community.trust.evidence.starts', { occasions: pair.start_occasions }));
            return (
              <li key={`${pair.a}-${pair.b}`}>
                {t('community.trust.evidence.pair', { a, b })} {parts.join(' ')}
              </li>
            );
          })}
        </ul>
      );
    default:
      return <span>{t('community.trust.evidence.members', { count })}</span>;
  }
}

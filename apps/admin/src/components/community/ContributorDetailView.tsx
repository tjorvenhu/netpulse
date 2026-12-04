'use client';

import { Award, ChevronDown, Undo2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  AdminAward,
  AdminContributorDetail,
  ContributorNode,
  ModerationAction,
} from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import {
  AsnLabel,
  AwardList,
  Button,
  CountryLabel,
  DataTable,
  DefinitionList,
  EmptyState,
  Menu,
  NodeStatusText,
  PageHeader,
  Panel,
  ScoreBreakdown,
  Section,
  Select,
  Tag,
  Textarea,
  TimeAgo,
  useAchievementName,
  useToast,
  Value,
  type DataTableColumn,
  type MenuItem,
} from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useCan } from '@/components/shell/session';
import { FormDialog } from '@/components/work/FormDialog';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import type { CatalogEntry } from './AchievementsView';
import { ProfileTags } from './ContributorsView';
import styles from './community.module.css';
import { trustTone } from './labels';

export interface ContributorDetailViewProps {
  initial: AdminContributorDetail;
  /** The catalog of distinctions. Empty when it could not be loaded. */
  catalog: CatalogEntry[];
  demo?: boolean | undefined;
}

const EMPTY_NODES: ContributorNode[] = [];
const EMPTY_AWARDS: AdminAward[] = [];

/** One contributor: account, signals, score, nodes, distinctions, and the actions of an operator. */
export function ContributorDetailView({ initial, catalog, demo }: ContributorDetailViewProps) {
  const t = useT();
  const client = useApiClient();
  const canWrite = useCan('community.write');
  const awardName = useAchievementName();
  const [detail, setDetail] = useState(initial);
  const [moderating, setModerating] = useState<ModerationAction | null>(null);
  const [awarding, setAwarding] = useState(false);
  const [revoking, setRevoking] = useState<AdminAward | null>(null);

  const reload = async () => {
    const fresh = await client.admin.community.contributors.get(detail.user_id);
    setDetail(fresh.data);
  };

  const title = detail.handle ?? detail.email;
  const moderationItems: MenuItem[] = [
    detail.hidden_by_admin
      ? { id: 'unhide', label: t('community.moderation.unhide') }
      : { id: 'hide', label: t('community.moderation.hide'), danger: true },
    detail.leaderboard_excluded
      ? { id: 'include', label: t('community.moderation.include') }
      : { id: 'exclude_from_leaderboard', label: t('community.moderation.exclude_from_leaderboard'), danger: true },
    ...(detail.handle ? [{ id: 'reset_handle', label: t('community.moderation.reset_handle'), danger: true }] : []),
  ];

  const nodes = detail.nodes ?? EMPTY_NODES;
  const allAwards = detail.all_awards ?? EMPTY_AWARDS;
  const nodeColumns = useMemo<DataTableColumn<ContributorNode>[]>(
    () => [
      { id: 'name', header: t('community.detail.node'), accessor: (row) => row.name, mono: true, width: 200 },
      { id: 'status', header: t('community.detail.status'), cell: (row) => <NodeStatusText status={row.status} size="sm" />, width: 140 },
      {
        id: 'trust',
        header: t('community.detail.trust'),
        cell: (row) => (
          <span className={styles.line}>
            <Tag tone={trustTone(row.trust_level)} size="sm">
              {t.dynamic(`state.trust.${row.trust_level}`, undefined, row.trust_level)}
            </Tag>
            <Value value={row.trust_score} unit="integer" />
          </span>
        ),
        width: 160,
      },
      { id: 'country', header: t('community.detail.country'), cell: (row) => <CountryLabel code={row.country} />, width: 180 },
      { id: 'asn', header: t('community.detail.network'), cell: (row) => <AsnLabel asn={row.asn} name={row.as_name || null} />, width: 240 },
      {
        id: 'counted',
        header: t('community.detail.counted'),
        cell: (row) =>
          row.contribution.counted ? (
            t('community.detail.countedYes')
          ) : (
            <span title={row.contribution.not_counted_reason ?? undefined}>{t('community.detail.countedNo')}</span>
          ),
        width: 100,
      },
      {
        id: 'heartbeat',
        header: t('community.detail.lastSeen'),
        cell: (row) => <TimeAgo at={row.last_heartbeat_at} />,
        width: 140,
      },
    ],
    [t],
  );

  const awardColumns = useMemo<DataTableColumn<AdminAward>[]>(
    () => [
      { id: 'key', header: t('community.detail.award'), accessor: (row) => awardName(row.key), width: 200 },
      {
        id: 'grade',
        header: t('community.detail.grade'),
        cell: (row) => (row.grade > 0 ? <Value value={row.grade} unit="integer" /> : <span className={styles.quiet}>{t('community.awards.gradeSingle')}</span>),
        width: 110,
      },
      { id: 'awarded_at', header: t('community.detail.awardedAt'), cell: (row) => <TimeAgo at={row.awarded_at} />, width: 130 },
      {
        id: 'origin',
        header: t('community.detail.origin'),
        accessor: (row) => t.dynamic(`community.detail.originValue.${row.origin}`, undefined, row.origin),
        width: 110,
      },
      {
        id: 'state',
        header: t('community.detail.state'),
        cell: (row) =>
          row.revoked_at ? (
            <span className={styles.line} title={row.revoked_reason}>
              <Tag tone="crit" size="sm">
                {t('community.detail.revoked')}
              </Tag>
              <TimeAgo at={row.revoked_at} />
            </span>
          ) : (
            <Tag tone="accent" size="sm">
              {t('community.detail.active')}
            </Tag>
          ),
        width: 170,
      },
      {
        id: 'note',
        header: t('community.detail.note'),
        accessor: (row) => (row.revoked_at ? row.revoked_reason : row.note),
        width: 260,
      },
      ...(canWrite
        ? [
            {
              id: 'actions',
              header: t('work.actions'),
              hideable: false,
              resizable: false,
              width: 120,
              cell: (row: AdminAward) =>
                row.revoked_at ? null : (
                  <span className={workStyles.cellActions}>
                    <Button size="sm" variant="ghost" iconStart={<Undo2 />} onPress={() => setRevoking(row)}>
                      {t('community.awards.revoke')}
                    </Button>
                  </span>
                ),
            } satisfies DataTableColumn<AdminAward>,
          ]
        : []),
    ],
    [t, awardName, canWrite],
  );

  return (
    <div className="np-stack">
      <PageHeader
        title={title}
        description={detail.handle ? detail.email : undefined}
        demo={demo}
        meta={<ProfileTags row={detail} />}
        actions={
          canWrite ? (
            <div className={styles.headActions}>
              <Button iconStart={<Award />} onPress={() => setAwarding(true)} isDisabled={catalog.length === 0}>
                {t('community.awards.award')}
              </Button>
              <Menu
                trigger={<Button iconEnd={<ChevronDown />}>{t('community.moderation.actions')}</Button>}
                items={moderationItems}
                onAction={(id) => setModerating(id as ModerationAction)}
                aria-label={t('community.moderation.actions')}
              />
            </div>
          ) : undefined
        }
      />

      <div className={styles.grid}>
        <Panel title={t('community.detail.account')} level={2}>
          <DefinitionList
            variant="rows"
            items={[
              { id: 'user', term: t('community.detail.userId'), value: <span className={styles.mono}>{detail.user_id}</span> },
              { id: 'email', term: t('community.contributors.email'), value: <span className={styles.mono}>{detail.email}</span> },
              {
                id: 'handle',
                term: t('community.detail.handle'),
                value: detail.handle ?? <span className={styles.quiet}>{t('community.contributors.noHandle')}</span>,
              },
              {
                id: 'name',
                term: t('community.detail.displayName'),
                value: detail.display_name || <span className={styles.quiet}>{t('community.detail.noDisplayName')}</span>,
              },
              { id: 'member', term: t('community.contributors.member'), value: <Value value={detail.member_number} unit="integer" /> },
              { id: 'joined', term: t('community.contributors.joined'), value: <TimeAgo at={detail.joined_at} /> },
              {
                id: 'leaderboard',
                term: t('community.detail.leaderboard'),
                value: detail.on_leaderboard ? t('community.detail.onLeaderboard') : t('community.detail.notOnLeaderboard'),
                note: detail.rank_overall !== null ? `${t('community.contributors.rank')} ${detail.rank_overall}` : undefined,
              },
              {
                id: 'eligible',
                term: t('community.detail.eligibility'),
                value:
                  detail.eligible === undefined ? (
                    <Value value={null} />
                  ) : detail.eligible ? (
                    t('community.detail.eligible')
                  ) : (
                    t('community.detail.notEligible')
                  ),
                note: detail.not_eligible_reason ?? undefined,
              },
              ...(detail.moderation_reason
                ? [{ id: 'moderation', term: t('community.detail.moderationReason'), value: detail.moderation_reason }]
                : []),
            ]}
          />
        </Panel>

        <Panel title={t('community.detail.signals')}>
          <p className={styles.note}>{t('community.detail.signalsDescription')}</p>
          {detail.flags.length > 0 ? (
            <ul className={styles.flags}>
              {detail.flags.map((flag) => (
                <li key={flag.code} className={styles.flag}>
                  <Tag tone="warn" size="sm">
                    {t.dynamic(`community.flag.${flag.code}`, undefined, flag.code)}
                  </Tag>
                  <span>{flag.text}</span>
                </li>
              ))}
            </ul>
          ) : (
            <p className={styles.note}>{t('community.detail.noSignals')}</p>
          )}
        </Panel>
      </div>

      <Section title={t('community.detail.score')}>
        <div className={styles.grid}>
          <Panel>
            <ScoreBreakdown
              components={detail.components ?? []}
              score={detail.score}
              eligible={detail.eligible ?? true}
              notEligibleReason={detail.not_eligible_reason ?? null}
            />
          </Panel>
          <Panel title={t('community.detail.history')} demo={demo}>
            {detail.history && detail.history.length > 0 ? (
              <TimeSeriesChart series={detail.history} aria-label={t('community.detail.historyLabel')} height={200} demo={demo ?? false} />
            ) : (
              <Value value={null} />
            )}
          </Panel>
        </div>
      </Section>

      <Section title={t('community.detail.nodes')} count={nodes.length}>
        {nodes.length > 0 ? (
          <DataTable
            columns={nodeColumns}
            rows={nodes}
            getRowId={(row) => row.id}
            aria-label={t('community.detail.nodesLabel')}
            hideToolbar
            demo={demo}
          />
        ) : (
          <EmptyState compact title={t('community.detail.noNodes')} />
        )}
      </Section>

      <Section title={t('community.detail.distinctions')}>
        <div className="np-stack">
          <Panel title={t('community.detail.awardsHeld')}>
            <AwardList awards={detail.achievements} definitions={catalog} emptyLabel={t('community.detail.noAwards')} />
          </Panel>
          {allAwards.length > 0 ? (
            <Section level={3} title={t('community.detail.awardsHistory')} count={allAwards.length}>
              <DataTable
                columns={awardColumns}
                rows={allAwards}
                getRowId={(row) => `${row.key}:${row.grade}`}
                aria-label={t('community.detail.awardsLabel')}
                hideToolbar
                demo={demo}
              />
            </Section>
          ) : null}
        </div>
      </Section>

      {canWrite && moderating ? (
        <ModerationDialog
          key={moderating}
          action={moderating}
          subject={title}
          onClose={() => setModerating(null)}
          onSubmit={async (reason) => {
            const result = await client.admin.community.contributors.moderate(detail.user_id, { action: moderating, reason });
            setDetail(result.data);
          }}
        />
      ) : null}
      {canWrite && awarding ? (
        <AwardDialog
          catalog={catalog}
          onClose={() => setAwarding(false)}
          onSubmit={async (key, grade, note) => {
            await client.admin.community.contributors.achievement(detail.user_id, { action: 'award', key, grade, note });
            await reload();
          }}
        />
      ) : null}
      {canWrite && revoking ? (
        <RevokeDialog
          key={`${revoking.key}:${revoking.grade}`}
          name={awardName(revoking.key)}
          onClose={() => setRevoking(null)}
          onSubmit={async (reason) => {
            await client.admin.community.contributors.achievement(detail.user_id, {
              action: 'revoke',
              key: revoking.key,
              grade: revoking.grade,
              reason,
            });
            await reload();
          }}
        />
      ) : null}
    </div>
  );
}

const REASON_REQUIRED: ReadonlySet<ModerationAction> = new Set(['hide', 'reset_handle', 'exclude_from_leaderboard']);

function ModerationDialog({
  action,
  subject,
  onClose,
  onSubmit,
}: {
  action: ModerationAction;
  subject: string;
  onClose: () => void;
  onSubmit: (reason: string) => Promise<void>;
}) {
  const t = useT();
  const toast = useToast();
  const [reason, setReason] = useState('');
  const required = REASON_REQUIRED.has(action);
  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={`${t.dynamic(`community.moderation.${action}`, undefined, action)}: ${subject}`}
      description={t.dynamic(`community.moderation.${action}Text`)}
      submitLabel={t.dynamic(`community.moderation.${action}`, undefined, action)}
      tone={required ? 'danger' : 'primary'}
      canSubmit={!required || reason.trim() !== ''}
      onSubmit={async () => {
        await onSubmit(reason.trim());
        toast.ok(t('community.moderation.done'));
      }}
    >
      {(errors) => (
        <Textarea
          label={t('work.reason')}
          description={required ? t('community.moderation.reasonRequired') : t('community.moderation.reasonOptional')}
          value={reason}
          onChange={setReason}
          rows={3}
          maxLength={500}
          isRequired={required}
          errorMessage={errors.reason}
          autoFocus
        />
      )}
    </FormDialog>
  );
}

function AwardDialog({
  catalog,
  onClose,
  onSubmit,
}: {
  catalog: CatalogEntry[];
  onClose: () => void;
  onSubmit: (key: string, grade: number, note: string) => Promise<void>;
}) {
  const t = useT();
  const toast = useToast();
  const awardName = useAchievementName();
  const [key, setKey] = useState<string | null>(null);
  const [grade, setGrade] = useState<string | null>(null);
  const [note, setNote] = useState('');
  const definition = catalog.find((entry) => entry.key === key);
  const graded = (definition?.grades ?? 1) > 1;
  const gradeItems = graded
    ? Array.from({ length: definition?.grades ?? 0 }, (_, index) => ({
        id: String(index + 1),
        label: t('community.awards.gradeValue', { grade: index + 1 }),
      }))
    : [{ id: '0', label: t('community.awards.gradeSingle') }];
  const gradeValue = graded ? (grade === null ? null : Number(grade)) : 0;

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('community.awards.awardTitle')}
      description={t('community.awards.awardText')}
      submitLabel={t('community.awards.award')}
      canSubmit={key !== null && gradeValue !== null}
      onSubmit={async () => {
        if (key === null || gradeValue === null) return;
        await onSubmit(key, gradeValue, note.trim());
        toast.ok(t('community.awards.awarded'));
      }}
    >
      {(errors) => (
        <>
          <Select
            label={t('community.awards.key')}
            items={catalog.map((entry) => ({ id: entry.key, label: awardName(entry.key, entry.name), description: entry.criteria }))}
            selectedKey={key}
            onSelectionChange={(next) => {
              setKey(next);
              setGrade(null);
            }}
            errorMessage={errors.key}
            isRequired
            fullWidth
          />
          <Select
            label={t('community.awards.grade')}
            items={gradeItems}
            selectedKey={graded ? grade : '0'}
            onSelectionChange={setGrade}
            isDisabled={!graded}
            errorMessage={errors.grade}
            fullWidth
          />
          <Textarea
            label={t('community.awards.note')}
            description={t('community.awards.noteHint')}
            value={note}
            onChange={setNote}
            rows={3}
            maxLength={500}
            errorMessage={errors.note}
          />
        </>
      )}
    </FormDialog>
  );
}

function RevokeDialog({ name, onClose, onSubmit }: { name: string; onClose: () => void; onSubmit: (reason: string) => Promise<void> }) {
  const t = useT();
  const toast = useToast();
  const [reason, setReason] = useState('');
  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t('community.awards.revokeTitle', { name })}
      description={t('community.awards.revokeText')}
      submitLabel={t('community.awards.revoke')}
      tone="danger"
      canSubmit={reason.trim() !== ''}
      onSubmit={async () => {
        await onSubmit(reason.trim());
        toast.ok(t('community.awards.revoked'));
      }}
    >
      {(errors) => (
        <Textarea
          label={t('work.reason')}
          description={t('community.moderation.reasonRequired')}
          value={reason}
          onChange={setReason}
          rows={3}
          maxLength={500}
          isRequired
          errorMessage={errors.reason}
          autoFocus
        />
      )}
    </FormDialog>
  );
}

'use client';

import { CircleCheck, CircleDashed, CloudDownload, LoaderCircle } from 'lucide-react';
import { useState } from 'react';

import {
  toApiError,
  type Envelope,
  type Problem,
  type ServerUpdateJob,
  type ServerUpdateStatus,
} from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  CodeBlock,
  DefinitionList,
  EmptyState,
  type DefinitionItem,
  ErrorState,
  Link,
  NoData,
  PageHeader,
  Panel,
  Section,
  Skeleton,
  TimeAgo,
  useConfirm,
  useToast,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import {
  ACTIVE_POLL_MS,
  IDLE_POLL_MS,
  isRestartError,
  isRunning,
  restartingView,
  stepStates,
  type StepState,
} from './updateProgress';
import styles from './UpdateView.module.css';

/** The one command that installs or repairs the host updater. */
export const INSTALL_COMMAND = 'sudo bash /opt/netpulse/infrastructure/install-server.sh';

export interface UpdateViewProps {
  /** What the server already fetched. undefined when that request failed. */
  initial: Envelope<ServerUpdateStatus> | undefined;
  /** Why the server request failed. */
  problem: Problem | undefined;
}

/**
 * Installed and available version, the button that asks the host updater for an update, and the
 * progress of that update. The page keeps asking while the stack restarts and the server and the
 * operations center do not answer.
 */
export function UpdateView({ initial, problem }: UpdateViewProps) {
  const t = useT();
  // Set after a request from this page, so the page keeps polling fast through the restart even
  // when the last answer it got was the "requested" one.
  const [watching, setWatching] = useState<string | null>(null);
  const [fast, setFast] = useState(() => isRunning(initial?.data.job));
  const query = useQuery('admin/system/update', (api, signal) => api.admin.update.status({ signal }), {
    fallbackData: initial,
    refreshInterval: fast ? ACTIVE_POLL_MS : IDLE_POLL_MS,
  });
  const { data, meta, error, reload } = query;
  const restarting = (watching !== null || isRunning(data?.job)) && isRestartError(error);

  // Poll fast while an update runs, while the server is away during one, and stop when it ended.
  const ended = watching !== null && data?.job?.id === watching && !isRunning(data.job) && !error;
  if (ended) setWatching(null);
  const nextFast = (watching !== null && !ended) || isRunning(data?.job) || restarting;
  if (nextFast !== fast) setFast(nextFast);

  const failure = error?.problem ?? (data ? undefined : problem);

  return (
    <div className="np-page np-stack">
      <PageHeader title={t('routes.update.title')} description={t('routes.update.description')} demo={meta?.demo} />
      {data ? (
        <UpdateBody
          status={data}
          demo={meta?.demo}
          generatedAt={meta?.generated_at}
          restarting={restarting}
          unreachable={!restarting && error !== undefined}
          onRequested={(id) => {
            setWatching(id);
            setFast(true);
            void reload();
          }}
        />
      ) : failure ? (
        <ErrorState problem={failure} onRetry={() => void reload()} />
      ) : (
        <div className={styles.skeleton} aria-busy="true">
          <Skeleton variant="block" height={120} />
          <Skeleton variant="block" height={240} />
        </div>
      )}
    </div>
  );
}

function UpdateBody({
  status,
  demo,
  generatedAt,
  restarting,
  unreachable,
  onRequested,
}: {
  status: ServerUpdateStatus;
  demo: boolean | undefined;
  generatedAt: string | undefined;
  restarting: boolean;
  unreachable: boolean;
  onRequested: (id: string) => void;
}) {
  const t = useT();
  const job = status.job;
  return (
    <>
      {!status.enabled ? (
        <Banner tone="info" title={t('update.disabledTitle')}>
          {t('update.disabledText')}
        </Banner>
      ) : !status.updater_installed ? (
        <Banner tone="warn" title={t('update.notInstalledTitle')}>
          <p>{t('update.notInstalledText')}</p>
          <CodeBlock code={INSTALL_COMMAND} title={t('update.installCommand')} language="bash" />
        </Banner>
      ) : null}

      {restarting ? (
        <Banner tone="info" title={t('update.job.restartingTitle')}>
          {t('update.job.restartingText')}
        </Banner>
      ) : unreachable ? (
        <Banner tone="warn" title={t('update.job.unreachableTitle')}>
          {t('update.job.unreachableText')}
        </Banner>
      ) : null}

      <Versions status={status} onRequested={onRequested} />

      {job ? <JobSection job={job} restarting={restarting} generatedAt={generatedAt} /> : null}

      {status.available ? (
        <Panel title={t('update.notes')} aside={`v${status.available.version}`} demo={demo}>
          {status.available.notes.trim() === '' ? (
            <p className={styles.quiet}>{t('update.notesEmpty')}</p>
          ) : (
            <pre className={styles.notes}>{status.available.notes}</pre>
          )}
          {status.available.notes_truncated ? <p className={styles.quiet}>{t('update.notesTruncated')}</p> : null}
        </Panel>
      ) : null}

      <Panel title={t('update.history.title')} padded={false} demo={demo}>
        {status.history.length === 0 ? (
          <EmptyState compact title={t('update.history.empty')} />
        ) : (
          <HistoryTable jobs={status.history} />
        )}
      </Panel>
    </>
  );
}

function Versions({ status, onRequested }: { status: ServerUpdateStatus; onRequested: (id: string) => void }) {
  const t = useT();
  const fmt = useFormatters();
  const api = useApiClient();
  const confirm = useConfirm();
  const toast = useToast();
  const canUpdate = useCan('system.update');
  const [busy, setBusy] = useState(false);
  const available = status.available;

  const request = async () => {
    if (!available) return;
    const ok = await confirm({
      title: t('update.confirmTitle', { version: available.version }),
      description: t('update.confirmText'),
      confirmLabel: t('update.confirmLabel'),
      tone: 'danger',
    });
    if (!ok) return;
    setBusy(true);
    try {
      const job = await api.admin.update.request({ version: available.version });
      toast.ok(t('update.requested', { version: available.version }));
      onRequested(job.data.id);
    } catch (error) {
      toast.error(t('update.requestFailed'), toApiError(error).problem.detail);
    } finally {
      setBusy(false);
    }
  };

  const items: DefinitionItem[] = [
    {
      id: 'installed',
      term: t('update.installed'),
      value: <span className="np-mono">{status.installed_version}</span>,
    },
  ];
  if (status.host_version !== null && status.host_version !== status.installed_version) {
    items.push({
      id: 'host',
      term: t('update.hostVersion'),
      value: <span className="np-mono">{status.host_version}</span>,
    });
  }
  items.push(
    {
      id: 'available',
      term: t('update.available'),
      value: available ? (
        <span className="np-mono">{available.version}</span>
      ) : (
        <NoData label={t('update.noRelease')} />
      ),
    },
    {
      id: 'published',
      term: t('update.published'),
      value: available?.published_at ? <span className="np-mono">{fmt.stamp(available.published_at)}</span> : <NoData />,
    },
    {
      id: 'release',
      term: t('update.release'),
      value: available?.html_url ? <Link href={available.html_url}>{t('update.openRelease')}</Link> : <NoData />,
    },
    {
      id: 'verified',
      term: t('update.verified'),
      value: available?.verified ? t('update.verifiedYes') : <NoData />,
    },
    { id: 'checked', term: t('update.checked'), value: <TimeAgo at={status.checked_at} /> },
    { id: 'heartbeat', term: t('update.heartbeat'), value: <TimeAgo at={status.updater_heartbeat_at} /> },
  );
  if (status.check_error) {
    items.push({ id: 'checkError', term: t('update.checkError'), value: <span>{status.check_error}</span> });
  }

  const blocked = status.blocked_reason;
  return (
    <Section title={t('update.versions')}>
      <div className={styles.top}>
        <DefinitionList variant="rows" dense items={items} />
        <div className={styles.action}>
          {status.can_request && canUpdate ? (
            <Button
              variant="primary"
              iconStart={<CloudDownload aria-hidden size={16} />}
              loading={busy}
              onPress={() => void request()}
            >
              {t('update.button')}
            </Button>
          ) : null}
          {status.can_request && !canUpdate ? <p className={styles.quiet}>{t('update.onlySuper')}</p> : null}
          {blocked !== null ? <p className={styles.quiet}>{t(`update.blocked.${blocked}`)}</p> : null}
        </div>
      </div>
    </Section>
  );
}

const STEP_ICON: Record<StepState, typeof CircleCheck> = {
  done: CircleCheck,
  current: LoaderCircle,
  waiting: CircleDashed,
};

/** A finished update counts as news on the page for this long. */
const RECENT_MS = 24 * 3600_000;

function JobSection({
  job,
  restarting,
  generatedAt,
}: {
  job: ServerUpdateJob;
  restarting: boolean;
  generatedAt: string | undefined;
}) {
  const t = useT();
  const running = isRunning(job);
  // While the server is away, the restart is the step that runs, whatever the last answer said.
  const steps = stepStates(restarting ? restartingView(job) : job);
  return (
    <Section
      title={running ? t('update.job.current', { version: job.version }) : t('update.job.last')}
      description={job.from_version ? t('update.job.from', { version: job.from_version }) : undefined}
    >
      {job.state === 'done' ? (
        <Banner tone="ok" title={t('update.job.doneTitle', { version: job.version })}>
          {job.finished_at && generatedAt && Date.parse(generatedAt) - Date.parse(job.finished_at) <= RECENT_MS ? (
            t('update.job.doneText')
          ) : (
            <>
              {t('update.history.finished')}: <TimeAgo at={job.finished_at} />
            </>
          )}
        </Banner>
      ) : null}
      {job.state === 'failed' ? <FailedJob job={job} /> : null}
      {steps.length > 0 && job.state !== 'done' ? (
        <ol className={styles.steps} aria-label={t('update.job.stepsLabel')}>
          {steps.map(({ step, state }) => {
            const Icon = STEP_ICON[state];
            return (
              <li key={step} className={styles.step} data-state={state} aria-current={state === 'current' ? 'step' : undefined}>
                <Icon aria-hidden size={16} className={styles.stepIcon} />
                <span className={styles.stepName}>{t(`update.step.${step}`)}</span>
                <span className={styles.stepState}>{t(`update.stepState.${state}`)}</span>
              </li>
            );
          })}
        </ol>
      ) : null}
    </Section>
  );
}

function FailedJob({ job }: { job: ServerUpdateJob }) {
  const t = useT();
  const reason = job.reason ?? 'unknown';
  const reasonKey = `update.reason.${reason}`;
  return (
    <Banner tone="crit" title={t('update.job.failedTitle', { version: job.version })}>
      <p>{t.has(reasonKey) ? t.dynamic(reasonKey) : job.message}</p>
      {job.message && t.has(reasonKey) ? <p className={styles.quiet}>{job.message}</p> : null}
      <p>{job.rolled_back ? t('update.job.rolledBack') : t('update.job.notRolledBack')}</p>
      <p>
        {job.backup ? (
          <>
            {t('update.job.backup')}: <span className="np-mono">{job.backup}</span>
          </>
        ) : (
          t('update.job.noBackup')
        )}
      </p>
      {job.log_tail.length > 0 ? (
        <details className={styles.log}>
          <summary>{t('update.job.log')}</summary>
          <pre>{job.log_tail.join('\n')}</pre>
        </details>
      ) : null}
    </Banner>
  );
}

function HistoryTable({ jobs }: { jobs: ServerUpdateJob[] }) {
  const t = useT();
  return (
    <table className={styles.table} aria-label={t('update.history.tableLabel')}>
      <thead>
        <tr>
          <th scope="col">{t('update.history.version')}</th>
          <th scope="col">{t('update.history.from')}</th>
          <th scope="col">{t('update.history.state')}</th>
          <th scope="col">{t('update.history.reason')}</th>
          <th scope="col" className={styles.end}>
            {t('update.history.started')}
          </th>
          <th scope="col" className={styles.end}>
            {t('update.history.finished')}
          </th>
        </tr>
      </thead>
      <tbody>
        {jobs.map((job) => {
          const reasonKey = `update.reason.${job.reason ?? ''}`;
          return (
            <tr key={job.id}>
              <th scope="row" className="np-mono">
                {job.version}
              </th>
              <td className="np-mono" data-label={t('update.history.from')}>
                {job.from_version ?? <NoData />}
              </td>
              <td data-label={t('update.history.state')}>
                <span className={styles.result} data-state={job.state}>
                  {job.state === 'done' ? <CircleCheck aria-hidden size={14} /> : null}
                  {t(`update.state.${job.state}`)}
                </span>
              </td>
              <td data-label={t('update.history.reason')}>
                {job.state !== 'failed' ? null : t.has(reasonKey) ? t.dynamic(reasonKey) : (job.reason ?? <NoData />)}
              </td>
              <td className={styles.end} data-label={t('update.history.started')}>
                <TimeAgo at={job.started_at} />
              </td>
              <td className={styles.end} data-label={t('update.history.finished')}>
                <TimeAgo at={job.finished_at} />
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

'use client';

import { Archive } from 'lucide-react';
import { useState, type ReactNode } from 'react';

import {
  toApiError,
  type Envelope,
  type ObservedState,
  type Problem,
  type ServerInstance,
  type ServerInstanceState,
  type SystemHealth,
} from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Button,
  DefinitionList,
  EmptyState,
  ErrorState,
  Freshness,
  PageHeader,
  Panel,
  Section,
  Skeleton,
  StatusMark,
  StatusText,
  Tag,
  TimeAgo,
  useConfirm,
  useToast,
  Value,
} from '@netpulse/ui';

import { fieldLabel, renderField, type FieldContext } from '@/components/records/cells';
import { EmergencyStopBanner } from '@/components/ops/EmergencyStop';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { formatSeconds } from './format';
import styles from './Health.module.css';

export interface HealthViewProps {
  /** What the server already fetched. undefined when that request failed. */
  initial: Envelope<SystemHealth> | undefined;
  /** Why the server request failed. Shown until the client has an answer of its own. */
  problem: Problem | undefined;
}

type Component = SystemHealth['components'][number];

/** The API checks its components every 15 seconds. */
const REFRESH_MS = 15_000;

/** State of every component of the platform, refreshed while the page is open. */
export function HealthView({ initial, problem }: HealthViewProps) {
  const t = useT();
  const query = useQuery('admin/system/health', (api, signal) => api.admin.health({ signal }), {
    fallbackData: initial,
    refreshInterval: REFRESH_MS,
  });
  const { data, meta, reload } = query;
  const failure = query.error?.problem ?? (data ? undefined : problem);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('routes.health.title')}
        description={t('routes.health.description')}
        demo={meta?.demo}
        meta={meta?.freshness ? <Freshness freshness={meta.freshness} /> : undefined}
      />
      <EmergencyStopBanner withLink />
      {data && meta ? (
        <HealthBody
          health={data}
          generatedAt={meta.generated_at}
          demo={meta.demo}
          onChange={() => void reload()}
        />
      ) : failure ? (
        <ErrorState problem={failure} onRetry={() => void reload()} />
      ) : (
        <div className={styles.skeleton} aria-busy="true">
          <Skeleton variant="block" height={96} />
          <Skeleton variant="block" height={320} />
        </div>
      )}
    </div>
  );
}

function HealthBody({
  health,
  generatedAt,
  demo,
  onChange,
}: {
  health: SystemHealth;
  generatedAt: string;
  demo: boolean | undefined;
  onChange: () => void;
}) {
  const t = useT();
  const fmt = useFormatters();
  // Uptime at the moment of the answer, so the number agrees with the rest of the page.
  const uptime = (Date.parse(generatedAt) - Date.parse(health.started_at)) / 1000;
  const operational = health.components.filter(
    (component) => component.state === 'operational',
  ).length;
  const attention = health.components.filter((component) => component.state !== 'operational');

  return (
    <>
      <Section title={t('health.overall')}>
        <div className={styles.top}>
          <div>
            <p className={styles.stateLine}>
              <StatusMark state={health.state} size="lg" />
              <span className={styles.stateWord}>{t(`state.observed.${health.state}`)}</span>
            </p>
            {attention.length > 0 ? (
              <ul className={styles.attention}>
                {attention.map((component) => (
                  <li key={component.id}>
                    <span className={styles.attentionName}>{component.name}</span>
                    <StatusText state={component.state} size="sm" />
                  </li>
                ))}
              </ul>
            ) : null}
          </div>
          <DefinitionList
            variant="rows"
            dense
            className={styles.facts}
            items={[
              {
                id: 'version',
                term: t('health.version'),
                value: <span className="np-mono">{health.version}</span>,
              },
              {
                id: 'commit',
                term: t('health.commit'),
                value: <span className="np-mono">{health.commit}</span>,
              },
              {
                id: 'started',
                term: t('health.started'),
                value: <span className="np-mono">{fmt.stamp(health.started_at)}</span>,
              },
              {
                id: 'uptime',
                term: t('health.uptime'),
                value: <Value value={uptime} unit="duration" />,
              },
            ]}
          />
        </div>
      </Section>

      <Panel
        title={t('health.components')}
        aside={t('health.summary', {
          ok: fmt.integer(operational),
          total: fmt.integer(health.components.length),
        })}
        padded={false}
        demo={demo}
      >
        {health.components.length === 0 ? (
          <EmptyState compact title={t('records.emptyTitle')} />
        ) : (
          <ComponentTable components={health.components} />
        )}
      </Panel>

      <Panel
        title={t('health.instances.title')}
        aside={t('health.instances.summary', {
          reporting: fmt.integer(health.instances.filter((i) => i.state === 'reporting').length),
          total: fmt.integer(health.instances.length),
        })}
        padded={false}
        demo={demo}
      >
        {health.instances.length === 0 ? (
          <EmptyState compact title={t('health.instances.empty')} />
        ) : (
          <InstanceTable instances={health.instances} onChange={onChange} />
        )}
      </Panel>
    </>
  );
}

/** Mark of a server process: shape and color from the observed states, the word next to it. */
const INSTANCE_MARK: Record<ServerInstanceState, ObservedState> = {
  reporting: 'operational',
  late: 'degraded',
  silent: 'outage',
};

function InstanceTable({ instances, onChange }: { instances: ServerInstance[]; onChange: () => void }) {
  const t = useT();
  const api = useApiClient();
  const confirm = useConfirm();
  const toast = useToast();
  const canRetire = useCan('settings.write');
  const [busy, setBusy] = useState<string | null>(null);

  const retire = async (instance: ServerInstance) => {
    const ok = await confirm({
      title: t('health.instances.retireTitle', { instance: instance.instance }),
      description: t('health.instances.retireDescription'),
      confirmLabel: t('health.instances.retire'),
      tone: 'danger',
    });
    if (!ok) return;
    setBusy(instance.instance);
    try {
      await api.admin.retireInstance(instance.instance);
      toast.ok(t('health.instances.retired', { instance: instance.instance }));
      onChange();
    } catch (error) {
      toast.error(t('health.instances.retireFailed'), toApiError(error).problem.detail);
    } finally {
      setBusy(null);
    }
  };

  return (
    <table className={styles.table} aria-label={t('health.instances.tableLabel')}>
      <thead>
        <tr>
          <th scope="col" className={styles.stateCol}>
            {t('health.state')}
          </th>
          <th scope="col">{t('health.instances.process')}</th>
          <th scope="col">{t('health.instances.components')}</th>
          <th scope="col" className={styles.end}>
            {t('health.instances.lastReport')}
          </th>
          <th scope="col" className={styles.end}>
            {t('health.instances.silentSince')}
          </th>
          {canRetire ? (
            <th scope="col" className={styles.end}>
              <span className="np-visually-hidden">{t('health.instances.actions')}</span>
            </th>
          ) : null}
        </tr>
      </thead>
      <tbody>
        {instances.map((instance) => (
          <tr key={instance.instance} data-state={INSTANCE_MARK[instance.state]}>
            <td className={styles.stateCol} data-label={t('health.state')}>
              <span className={styles.instanceState}>
                <StatusMark state={INSTANCE_MARK[instance.state]} size="sm" />
                {t(`health.instances.state.${instance.state}`)}
              </span>
            </td>
            <th scope="row" className={styles.name}>
              <span className="np-mono">{instance.instance}</span>
              {instance.self ? (
                <>
                  {' '}
                  <Tag size="sm">{t('health.instances.self')}</Tag>
                </>
              ) : null}
            </th>
            <td className={styles.detail} data-label={t('health.instances.components')}>
              {instance.components.length > 0 ? (
                instance.components.join(', ')
              ) : (
                <span className={styles.quiet}>{t('health.instances.noComponents')}</span>
              )}
            </td>
            <td className={styles.end} data-label={t('health.instances.lastReport')}>
              <TimeAgo at={instance.last_report_at} emptyLabel={t('health.instances.noData')} />
            </td>
            <td className={styles.end} data-label={t('health.instances.silentSince')}>
              {instance.silent_since ? (
                <TimeAgo at={instance.silent_since} />
              ) : (
                <span className={styles.quiet}>{t('health.instances.notSilent')}</span>
              )}
            </td>
            {canRetire ? (
              <td className={styles.end}>
                {instance.state !== 'reporting' ? (
                  <Button
                    size="sm"
                    variant="danger"
                    iconStart={<Archive aria-hidden size={14} />}
                    loading={busy === instance.instance}
                    onPress={() => void retire(instance)}
                  >
                    {t('health.instances.retire')}
                  </Button>
                ) : null}
              </td>
            ) : null}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function ComponentTable({ components }: { components: Component[] }) {
  const t = useT();
  return (
    <table className={styles.table} aria-label={t('health.tableLabel')}>
      <thead>
        <tr>
          <th scope="col" className={styles.stateCol}>
            {t('health.state')}
          </th>
          <th scope="col">{t('health.component')}</th>
          <th scope="col">{t('health.detail')}</th>
          <th scope="col">{t('health.metrics')}</th>
          <th scope="col" className={styles.end}>
            {t('health.checked')}
          </th>
        </tr>
      </thead>
      <tbody>
        {components.map((component) => (
          <tr key={component.id} data-state={component.state}>
            <td className={styles.stateCol} data-label={t('health.state')}>
              <StatusText state={component.state} size="sm" />
            </td>
            <th scope="row" className={styles.name}>
              {component.name}
            </th>
            <td className={styles.detail} data-label={t('health.detail')}>
              {component.detail ? (
                component.detail
              ) : (
                <span className={styles.quiet}>{t('health.noDetail')}</span>
              )}
            </td>
            <td className={styles.metricsCell} data-label={t('health.metrics')}>
              <Metrics metrics={component.metrics} />
            </td>
            <td className={styles.end} data-label={t('health.checked')}>
              <TimeAgo at={component.checked_at} />
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function Metrics({ metrics }: { metrics: Component['metrics'] }) {
  const t = useT();
  const fmt = useFormatters();
  const entries = Object.entries(metrics);
  if (entries.length === 0) return <span className={styles.quiet}>{t('health.noMetrics')}</span>;

  const ctx: FieldContext = { t, fmt };
  const render = (name: string, value: number | string | null): ReactNode => {
    if (typeof value === 'number') {
      if (name.endsWith('_per_sec')) return <Value value={value} unit="per_sec" />;
      if (name.endsWith('_sec') || name.endsWith('_sec_ago'))
        return <Value value={value} format={formatSeconds(fmt)} />;
    }
    if (typeof value === 'string' && name.endsWith('_status')) {
      return t.dynamic(`overview.scheduler.status.${value}`, undefined, value);
    }
    return renderField(name, value, metrics, ctx);
  };

  return (
    <dl className={styles.metrics}>
      {entries.map(([name, value]) => (
        <div key={name} className={styles.metric}>
          <dt>{t.dynamic(`health.metric.${name}`, undefined, fieldLabel(name, t))}</dt>
          <dd>{render(name, value)}</dd>
        </div>
      ))}
    </dl>
  );
}

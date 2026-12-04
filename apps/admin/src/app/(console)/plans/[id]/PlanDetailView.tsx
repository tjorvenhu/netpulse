'use client';

import { ArrowLeft, FlaskConical, Pause, Pencil, Play } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import {
  toApiError,
  type Envelope,
  type MeasurementPlan,
  type PlanSimulation,
} from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Banner,
  Button,
  CodeBlock,
  DefinitionList,
  Menu,
  PageHeader,
  Panel,
  Section,
  Stat,
  Tag,
  TimeAgo,
  type MenuEntry,
} from '@netpulse/ui';

import { AssignmentTable } from '@/components/ops/planning/AssignmentTable';
import { usePlanActions, type PlanActionKind } from '@/components/ops/planning/PlanActions';
import { SimulationResult } from '@/components/ops/planning/SimulationResult';
import { PlanStatusLabel } from '@/components/ops/planning/StateLabel';
import opsStyles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

export function PlanDetailView({
  id,
  initial,
}: {
  id: string;
  initial: Envelope<MeasurementPlan>;
}) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const api = useApiClient();
  const query = useQuery(
    `admin/plans/${id}`,
    (client, signal) => client.admin.plans.get(id, { signal }),
    {
      fallbackData: initial,
      refreshInterval: 60_000,
    },
  );
  const plan = query.data ?? initial.data;

  const actions = usePlanActions((changed) => {
    if (changed === null) {
      router.push('/plans');
      return;
    }
    query.write({ ...initial, data: changed });
  });
  const { menu, start, canWrite } = actions;

  const [simulation, setSimulation] = useState<PlanSimulation | null>(null);
  const [simulationError, setSimulationError] = useState<string | null>(null);
  const [simulating, setSimulating] = useState(false);
  const simulate = async () => {
    setSimulating(true);
    setSimulationError(null);
    try {
      setSimulation(
        (
          await api.admin.plans.simulate({
            id: plan.id,
            name: plan.name,
            measurement_type: plan.measurement_type,
            params: plan.params,
            interval_sec: plan.interval_sec,
            timeout_ms: plan.timeout_ms,
            priority: plan.priority,
            bucket: plan.bucket,
            target_selector: plan.target_selector,
            node_selector: plan.node_selector,
            nodes_per_target: plan.nodes_per_target,
            min_distinct_asns: plan.min_distinct_asns,
            max_distance_km: plan.max_distance_km,
            ip_versions: plan.ip_versions,
          })
        ).data,
      );
    } catch (cause) {
      setSimulation(null);
      setSimulationError(toApiError(cause).problem.detail || t('opsPlanning.simulation.failed'));
    } finally {
      setSimulating(false);
    }
  };

  const ts = plan.target_selector;
  const ns = plan.node_selector;
  const none = t('common.none');
  const list = (values: readonly string[] | undefined, label?: (value: string) => string) =>
    values && values.length > 0 ? (
      <span className={opsStyles.tags}>
        {values.map((value) => (
          <Tag key={value} size="sm">
            {label ? label(value) : value}
          </Tag>
        ))}
      </span>
    ) : (
      <span className={opsStyles.quiet}>{none}</span>
    );

  const more = useMemo<MenuEntry[]>(
    () =>
      menu(plan).filter(
        (entry) => entry.id !== 'edit' && entry.id !== 'activate' && entry.id !== 'pause',
      ),
    [menu, plan],
  );
  const allowed = canWrite ? menu(plan).map((entry) => entry.id) : [];

  return (
    <>
      <PageHeader
        title={plan.name}
        description={
          <span className={opsStyles.actions}>
            <PlanStatusLabel status={plan.status} />
            <span>{t(`opsPlanning.type.${plan.measurement_type}`)}</span>
            <span>{t('opsPlanning.interval', { value: fmt.duration(plan.interval_sec) })}</span>
            {plan.built_in ? <Tag size="sm">{t('opsPlanning.plans.builtIn')}</Tag> : null}
          </span>
        }
        demo={query.meta?.demo}
        actions={
          <>
            <Button variant="ghost" href="/plans" iconStart={<ArrowLeft />}>
              {t('opsPlanning.planDetail.back')}
            </Button>
            {allowed.includes('edit') ? (
              <Button iconStart={<Pencil />} onPress={() => start('edit', plan)}>
                {t('opsPlanning.plans.actions.edit')}
              </Button>
            ) : null}
            {allowed.includes('activate') ? (
              <Button
                variant="primary"
                iconStart={<Play />}
                onPress={() => start('activate', plan)}
              >
                {t('opsPlanning.plans.actions.activate')}
              </Button>
            ) : null}
            {allowed.includes('pause') ? (
              <Button iconStart={<Pause />} onPress={() => start('pause', plan)}>
                {t('opsPlanning.plans.actions.pause')}
              </Button>
            ) : null}
            {more.length > 0 ? (
              <Menu
                aria-label={t('opsPlanning.plans.actions.menu', { name: plan.name })}
                placement="bottom end"
                trigger={<Button variant="ghost">{t('common.more')}</Button>}
                items={more}
                onAction={(key) => start(key as PlanActionKind, plan)}
              />
            ) : null}
          </>
        }
      />

      {plan.description ? <p className={opsStyles.hint}>{plan.description}</p> : null}

      <div className={opsStyles.stats}>
        <Stat
          label={t('opsPlanning.plans.columns.targets')}
          value={plan.live.targets}
          unit="integer"
        />
        <Stat
          label={t('opsPlanning.planDetail.nodesOnline')}
          value={plan.live.nodes}
          unit="integer"
        />
        <Stat
          label={t('opsPlanning.plans.columns.assignments')}
          value={plan.live.assignments}
          unit="integer"
        />
        <Stat
          label={t('opsPlanning.plans.columns.requests')}
          value={plan.live.requests_per_min}
          unit="integer"
        />
      </div>

      <Section title={t('opsPlanning.planDetail.settings')}>
        <Panel>
          <DefinitionList
            variant="columns"
            items={[
              {
                id: 'type',
                term: t('opsPlanning.planForm.type'),
                value: t(`opsPlanning.type.${plan.measurement_type}`),
              },
              {
                id: 'interval',
                term: t('opsPlanning.planForm.intervalSec'),
                value: fmt.duration(plan.interval_sec),
              },
              {
                id: 'timeout',
                term: t('opsPlanning.planForm.timeoutMs'),
                value: `${fmt.integer(plan.timeout_ms)} ms`,
              },
              {
                id: 'priority',
                term: t('opsPlanning.planForm.priority'),
                value: fmt.integer(plan.priority),
              },
              {
                id: 'bucket',
                term: t('opsPlanning.planForm.bucket'),
                value: t(`state.bucket.${plan.bucket}`),
              },
              {
                id: 'per-target',
                term: t('opsPlanning.planForm.nodesPerTarget'),
                value: fmt.integer(plan.nodes_per_target),
              },
              {
                id: 'asns',
                term: t('opsPlanning.planForm.minAsns'),
                value: fmt.integer(plan.min_distinct_asns),
              },
              {
                id: 'distance',
                term: t('opsPlanning.planForm.maxDistance'),
                value:
                  plan.max_distance_km === null
                    ? t('opsPlanning.planDetail.noLimit')
                    : `${fmt.integer(plan.max_distance_km)} km`,
              },
              {
                id: 'ip',
                term: t('opsPlanning.planForm.ipVersions'),
                value: plan.ip_versions
                  .map((version) =>
                    t(version === 4 ? 'opsPlanning.ipVersion.v4' : 'opsPlanning.ipVersion.v6'),
                  )
                  .join(', '),
              },
              {
                id: 'created',
                term: t('opsPlanning.planDetail.created'),
                value: <TimeAgo at={plan.created_at} />,
              },
              {
                id: 'updated',
                term: t('opsPlanning.planDetail.updated'),
                value: <TimeAgo at={plan.updated_at} />,
              },
            ]}
          />
        </Panel>
      </Section>

      <Section title={t('opsPlanning.planDetail.selectors')}>
        <Panel>
          <DefinitionList
            variant="columns"
            items={[
              {
                id: 'categories',
                term: t('opsPlanning.selector.categories'),
                value: list(ts.categories, (value) =>
                  t.dynamic(`state.targetCategory.${value}`, undefined, value),
                ),
              },
              {
                id: 'targets',
                term: t('opsPlanning.selector.targetIds'),
                value: list(ts.target_ids),
              },
              { id: 'tags', term: t('opsPlanning.selector.tags'), value: list(ts.tags) },
              {
                id: 'countries',
                term: t('opsPlanning.selector.countries'),
                value: list(ts.countries),
              },
              { id: 'groups', term: t('opsPlanning.selector.groups'), value: list(ns.group_ids) },
              {
                id: 'node-countries',
                term: `${t('opsPlanning.selector.nodes')}: ${t('opsPlanning.selector.countries')}`,
                value: list(ns.countries),
              },
              {
                id: 'network-types',
                term: t('opsPlanning.selector.networkTypes'),
                value: list(ns.network_types),
              },
              {
                id: 'trust',
                term: t('opsPlanning.selector.minTrust'),
                value: ns.min_trust
                  ? t(`state.trust.${ns.min_trust}`)
                  : t('opsPlanning.planForm.minTrustAny'),
              },
              {
                id: 'ipv6',
                term: t('opsPlanning.selector.requireIpv6'),
                value: ns.require_ipv6 ? t('common.yes') : t('common.no'),
              },
            ]}
          />
        </Panel>
      </Section>

      <Section title={t('opsPlanning.planDetail.params')}>
        {Object.keys(plan.params).length === 0 ? (
          <p className={opsStyles.hint}>{t('opsPlanning.planDetail.noParams')}</p>
        ) : (
          <CodeBlock code={JSON.stringify(plan.params, null, 2)} language="json" />
        )}
      </Section>

      {canWrite ? (
        <Section
          title={t('opsPlanning.simulation.title')}
          description={t('opsPlanning.simulation.hint')}
          aside={
            <Button
              iconStart={<FlaskConical />}
              loading={simulating}
              onPress={() => void simulate()}
            >
              {t('opsPlanning.plans.actions.simulate')}
            </Button>
          }
        >
          {simulationError ? <Banner tone="crit">{simulationError}</Banner> : null}
          {simulation ? <SimulationResult result={simulation} /> : null}
        </Section>
      ) : null}

      <Section title={t('opsPlanning.planDetail.assignments')}>
        <AssignmentTable
          params={{ plan: plan.id }}
          hidePlan
          emptyText={t('opsPlanning.planDetail.assignmentsEmpty')}
          storageKey="admin.plan.assignments"
        />
      </Section>

      {actions.dialogs}
    </>
  );
}

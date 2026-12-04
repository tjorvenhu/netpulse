'use client';

import { ArrowLeft, Pause, Pencil, Play } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import type { Campaign, Envelope } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  Button,
  DefinitionList,
  Link,
  Menu,
  PageHeader,
  Panel,
  Section,
  Tag,
  TimeAgo,
} from '@netpulse/ui';

import {
  useCampaignActions,
  type CampaignActionKind,
} from '@/components/ops/planning/CampaignActions';
import {
  CAMPAIGN_KINDS,
  isMeasurementType,
  JOB_STATUSES,
} from '@/components/ops/planning/constants';
import { JobTable } from '@/components/ops/planning/JobTable';
import { CampaignStatusLabel, JobStatusLabel } from '@/components/ops/planning/StateLabel';
import opsStyles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

export function CampaignDetailView({ id, initial }: { id: string; initial: Envelope<Campaign> }) {
  const t = useT();
  const fmt = useFormatters();
  const router = useRouter();
  const query = useQuery(
    `admin/campaigns/${id}`,
    (client, signal) => client.admin.campaigns.get(id, { signal }),
    {
      fallbackData: initial,
      refreshInterval: 30_000,
    },
  );
  const campaign = query.data ?? initial.data;
  const [version, setVersion] = useState(0);

  const actions = useCampaignActions((changed) => {
    if (changed === null) {
      router.push('/campaigns');
      return;
    }
    query.write({ ...initial, data: changed });
    setVersion((current) => current + 1);
  });
  const { menu, start, canWrite } = actions;
  const allowed = canWrite ? menu(campaign).map((entry) => entry.id) : [];
  const more = useMemo(
    () => menu(campaign).filter((entry) => entry.id === 'cancel' || entry.id === 'delete'),
    [menu, campaign],
  );
  const jobParams = useMemo(() => ({ campaign: campaign.id }), [campaign.id]);

  const kind = (CAMPAIGN_KINDS as readonly string[]).includes(campaign.kind)
    ? t(`opsPlanning.campaigns.kind.${campaign.kind as (typeof CAMPAIGN_KINDS)[number]}`)
    : campaign.kind;
  const type = isMeasurementType(campaign.measurement_type)
    ? t(`opsPlanning.type.${campaign.measurement_type}`)
    : campaign.measurement_type;
  const ns = campaign.node_selector;
  const tags = (values: readonly string[] | undefined) =>
    values && values.length > 0 ? (
      <span className={opsStyles.tags}>
        {values.map((value) => (
          <Tag key={value} size="sm">
            {value}
          </Tag>
        ))}
      </span>
    ) : (
      <span className={opsStyles.quiet}>{t('common.none')}</span>
    );

  return (
    <>
      <PageHeader
        title={campaign.name}
        description={
          <span className={opsStyles.actions}>
            <CampaignStatusLabel status={campaign.status} />
            <span>{kind}</span>
            <span>{type}</span>
          </span>
        }
        demo={query.meta?.demo}
        actions={
          <>
            <Button variant="ghost" href="/campaigns" iconStart={<ArrowLeft />}>
              {t('opsPlanning.campaigns.detail.back')}
            </Button>
            {allowed.includes('edit') ? (
              <Button iconStart={<Pencil />} onPress={() => start('edit', campaign)}>
                {t('opsPlanning.campaigns.actions.edit')}
              </Button>
            ) : null}
            {allowed.includes('pause') ? (
              <Button iconStart={<Pause />} onPress={() => start('pause', campaign)}>
                {t('opsPlanning.campaigns.actions.pause')}
              </Button>
            ) : null}
            {allowed.includes('resume') ? (
              <Button
                variant="primary"
                iconStart={<Play />}
                onPress={() => start('resume', campaign)}
              >
                {t('opsPlanning.campaigns.actions.resume')}
              </Button>
            ) : null}
            {more.length > 0 ? (
              <Menu
                aria-label={t('opsPlanning.campaigns.actions.menu', { name: campaign.name })}
                placement="bottom end"
                trigger={<Button variant="ghost">{t('common.more')}</Button>}
                items={more}
                onAction={(key) => start(key as CampaignActionKind, campaign)}
              />
            ) : null}
          </>
        }
      />

      <Section title={t('opsPlanning.campaigns.detail.settings')}>
        <Panel>
          <DefinitionList
            variant="columns"
            items={[
              {
                id: 'start',
                term: t('opsPlanning.campaigns.form.startsAt'),
                value: fmt.dateTime(campaign.starts_at),
              },
              {
                id: 'end',
                term: t('opsPlanning.campaigns.form.endsAt'),
                value: fmt.dateTime(campaign.ends_at),
              },
              {
                id: 'max',
                term: t('opsPlanning.campaigns.form.maxJobs'),
                value: fmt.integer(campaign.max_jobs),
              },
              {
                id: 'targets',
                term: t('opsPlanning.campaigns.form.targets'),
                value: (
                  <span className={opsStyles.tags}>
                    {campaign.targets.map((target) => (
                      <Link
                        key={target.id}
                        href={`/targets/${encodeURIComponent(target.id)}`}
                        variant="quiet"
                      >
                        {target.name}
                      </Link>
                    ))}
                  </span>
                ),
              },
              {
                id: 'countries',
                term: `${t('opsPlanning.selector.nodes')}: ${t('opsPlanning.selector.countries')}`,
                value: tags(ns.countries),
              },
              {
                id: 'network-types',
                term: t('opsPlanning.selector.networkTypes'),
                value: tags(ns.network_types),
              },
              { id: 'groups', term: t('opsPlanning.selector.groups'), value: tags(ns.group_ids) },
              {
                id: 'trust',
                term: t('opsPlanning.selector.minTrust'),
                value: ns.min_trust
                  ? t.dynamic(`state.trust.${ns.min_trust}`, undefined, ns.min_trust)
                  : t('opsPlanning.planForm.minTrustAny'),
              },
              {
                id: 'ipv6',
                term: t('opsPlanning.selector.requireIpv6'),
                value: ns.require_ipv6 ? t('common.yes') : t('common.no'),
              },
              {
                id: 'incident',
                term: t('opsPlanning.campaigns.detail.incident'),
                value: campaign.incident_id ? (
                  <span className={opsStyles.mono}>{campaign.incident_id}</span>
                ) : (
                  t('opsPlanning.campaigns.detail.noIncident')
                ),
              },
              {
                id: 'created',
                term: t('opsPlanning.campaigns.detail.created'),
                value: <TimeAgo at={campaign.created_at} />,
              },
              {
                id: 'updated',
                term: t('opsPlanning.campaigns.detail.updated'),
                value: <TimeAgo at={campaign.updated_at} />,
              },
            ]}
          />
        </Panel>
      </Section>

      <Section title={t('opsPlanning.campaigns.detail.byStatus')}>
        <Panel>
          <DefinitionList
            variant="columns"
            dense
            items={JOB_STATUSES.map((status) => ({
              id: status,
              term: <JobStatusLabel status={status} />,
              value: fmt.integer(campaign.live.by_status[status] ?? 0),
            }))}
          />
        </Panel>
      </Section>

      <Section title={t('opsPlanning.campaigns.detail.jobs')}>
        <JobTable
          params={jobParams}
          hideCampaign
          version={version}
          storageKey="admin.campaign.jobs"
          emptyTitle={t('opsPlanning.jobs.emptyTitle')}
          emptyText={t('opsPlanning.campaigns.detail.jobsEmpty')}
        />
      </Section>

      {actions.dialogs}
    </>
  );
}

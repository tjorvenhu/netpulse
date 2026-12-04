'use client';

import { ArrowLeft } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useMemo, useState, type FormEvent } from 'react';

import type { ContributorNode, ContributorNodePatch } from '@netpulse/api-client';
import { useMutation } from '@netpulse/api-client/react';
import { useFormatters, useLocale } from '@netpulse/i18n/react';
import {
  AsnLabel,
  Banner,
  Button,
  Checkbox,
  CodeBlock,
  Combobox,
  CountryLabel,
  DefinitionList,
  Dialog,
  EmptyState,
  ErrorState,
  Input,
  Link,
  NodeStatusText,
  PageHeader,
  RadioGroup,
  Section,
  Skeleton,
  Stat,
  TimeAgo,
  toast,
  useConfirm,
  Value,
} from '@netpulse/ui';
import { TimeSeriesChart } from '@netpulse/ui/charts';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { countryItems } from './countries';
import { ErasureStatus } from './ErasureStatus';
import { erasureOpen, erasureProgress, latestErasure } from './deletion';
import { TrustExplanation, TrustLevelText } from './TrustLevel';
import { useFreshQuery } from './useFreshQuery';

const UNINSTALL_COMMAND = 'sudo sh netpulse-install.sh --uninstall';

/** One own node: state, statistics, contribution, place, and what the owner may change. */
export function NodeDetailView({ id }: { id: string }) {
  const t = useT();
  const query = useFreshQuery(`me/contributor/nodes/${id}`, (api, signal) =>
    api.public.contributor.nodes.get(id, { signal }),
  );
  const { data, meta, error, reload } = query;

  const back = (
    <Link href="/account" variant="quiet" className={styles.back}>
      <ArrowLeft aria-hidden="true" size={14} />
      <span>{t('account.node.back')}</span>
    </Link>
  );

  if (!data) {
    if (error?.status === 404) {
      return (
        <>
          {back}
          <EmptyState
            title={t('account.node.notFoundTitle')}
            description={t('account.node.notFoundText')}
          />
        </>
      );
    }
    return (
      <>
        {back}
        {error ? (
          <ErrorState problem={error.problem} onRetry={() => void reload()} />
        ) : (
          <Skeleton height={360} />
        )}
      </>
    );
  }

  const name = data.display_name || data.name;
  return (
    <>
      {back}
      <PageHeader
        title={name}
        description={data.display_name ? <span className="np-mono">{data.name}</span> : undefined}
        demo={meta?.demo}
      />
      <div className={styles.columns}>
        <div className="np-stack">
          <StateSection node={data} />
          <StatsSection node={data} />
          {data.history.length > 0 ? (
            <Section title={t('account.node.historyTitle')}>
              <TimeSeriesChart
                aria-label={t('account.node.historyLabel')}
                series={data.history}
                height={220}
                showNoDataBand
                demo={meta?.demo}
              />
            </Section>
          ) : null}
          <ContributionSection node={data} />
          <PlaceSection node={data} />
        </div>
        <div className="np-stack">
          <SettingsSection node={data} onChange={() => void reload()} />
          <Section title={t('account.trust.title')}>
            <TrustExplanation current={data.trust_level} />
          </Section>
        </div>
      </div>
    </>
  );
}

function StateSection({ node }: { node: ContributorNode }) {
  const t = useT();
  const fmt = useFormatters();
  const missing = Object.entries(node.missing_capabilities);
  return (
    <Section title={t('account.node.statusTitle')}>
      <div className="np-stack">
        {node.update_available ? (
          <Banner tone="info">
            {t('account.node.updateAvailable', { version: node.update_available })}
          </Banner>
        ) : null}
        <DefinitionList
          variant="rows"
          dense
          items={[
            {
              id: 'status',
              term: t('account.node.status'),
              value: <NodeStatusText status={node.status} />,
            },
            ...(node.status_reason
              ? [{ id: 'reason', term: t('account.node.reason'), value: node.status_reason }]
              : []),
            {
              id: 'trust',
              term: t('account.node.trust'),
              value: (
                <span>
                  <TrustLevelText level={node.trust_level} />
                  {', '}
                  {t('account.trust.score', { score: fmt.integer(node.trust_score) })}
                </span>
              ),
            },
            {
              id: 'heartbeat',
              term: t('account.node.lastHeartbeat'),
              value: <TimeAgo at={node.last_heartbeat_at} />,
            },
            {
              id: 'registered',
              term: t('account.node.registered'),
              value: fmt.date(node.registered_at),
            },
            {
              id: 'version',
              term: t('account.node.version'),
              value: <span className="np-mono">{node.agent_version}</span>,
            },
            { id: 'profile', term: t('account.node.profile'), value: node.profile },
            {
              id: 'types',
              term: t('account.node.types'),
              value: node.types.length > 0 ? node.types.join(', ') : <Value value={null} />,
            },
            ...(missing.length > 0
              ? [
                  {
                    id: 'missing',
                    term: t('account.node.missing'),
                    value: (
                      <ul className={styles.plain}>
                        {missing.map(([type, reason]) => (
                          <li key={type}>
                            <span className="np-mono">{type}</span>: {reason}
                          </li>
                        ))}
                      </ul>
                    ),
                  },
                ]
              : []),
          ]}
        />
      </div>
    </Section>
  );
}

function StatsSection({ node }: { node: ContributorNode }) {
  const t = useT();
  const { stats } = node;
  return (
    <Section title={t('account.node.statsTitle')}>
      <div className={styles.statGrid}>
        <Stat label={t('account.node.uptime')} value={stats.uptime_30d} unit="ratio" inline />
        <Stat
          label={t('account.node.success')}
          value={stats.success_rate_30d}
          unit="ratio"
          inline
        />
        <Stat
          label={t('account.node.measurements24h')}
          value={stats.measurements_24h}
          unit="integer"
          inline
        />
        <Stat
          label={t('account.node.measurements30d')}
          value={stats.measurements_30d}
          unit="compact"
          inline
        />
        <Stat
          label={t('account.node.traffic24h')}
          value={stats.traffic_bytes_24h}
          unit="bytes"
          inline
        />
        <Stat
          label={t('account.node.traffic30d')}
          value={stats.traffic_bytes_30d}
          unit="bytes"
          inline
        />
        <Stat label={t('account.node.cpu')} value={stats.cpu_percent} unit="percent" inline />
        <Stat
          label={t('account.node.memory')}
          value={stats.memory_rss_mb === null ? null : stats.memory_rss_mb * 1024 * 1024}
          unit="bytes"
          inline
        />
        <Stat
          label={t('account.node.assignments')}
          value={stats.assignments}
          unit="integer"
          inline
        />
      </div>
    </Section>
  );
}

function ContributionSection({ node }: { node: ContributorNode }) {
  const t = useT();
  const { contribution } = node;
  return (
    <Section title={t('account.node.contributionTitle')}>
      <DefinitionList
        variant="rows"
        dense
        items={[
          {
            id: 'counted',
            term: t('account.node.counted'),
            value: contribution.counted
              ? t('account.nodes.countedYes')
              : contribution.not_counted_reason
                ? `${t('account.nodes.countedNo')}. ${contribution.not_counted_reason}`
                : t('account.nodes.countedNo'),
          },
          {
            id: 'rarity',
            term: t('account.node.rarity'),
            value: (
              <span className={styles.block}>
                <Value value={contribution.rarity} unit="ratio" />
                {contribution.rarity_reasons.length > 0 ? (
                  <ul className={styles.plain}>
                    {contribution.rarity_reasons.map((reason) => (
                      <li key={reason.code}>{reason.text}</li>
                    ))}
                  </ul>
                ) : null}
              </span>
            ),
          },
          {
            id: 'representative',
            term: t('account.node.representative'),
            value: contribution.is_representative
              ? t('account.nodes.countedYes')
              : t('account.node.representativeNo'),
          },
        ]}
      />
    </Section>
  );
}

function PlaceSection({ node }: { node: ContributorNode }) {
  const t = useT();
  return (
    <Section title={t('account.node.placeTitle')} description={t('account.node.placePrivate')}>
      <DefinitionList
        variant="rows"
        dense
        items={[
          {
            id: 'country',
            term: t('account.node.country'),
            value: (
              <span>
                <CountryLabel code={node.country} />{' '}
                <span className={styles.quiet}>
                  (
                  {node.location_override
                    ? t('account.node.corrected')
                    : t('account.node.estimated')}
                  )
                </span>
              </span>
            ),
          },
          {
            id: 'region',
            term: t('account.node.region'),
            value: node.region_name || <Value value={null} />,
          },
          { id: 'city', term: t('account.node.city'), value: node.city || <Value value={null} /> },
          {
            id: 'network',
            term: t('account.node.network'),
            value: <AsnLabel asn={node.asn} name={node.as_name} />,
          },
          {
            id: 'type',
            term: t('account.node.networkType'),
            value: t(`state.networkType.${node.network_type}`),
          },
          {
            id: 'ipv4',
            term: t('account.node.ipv4'),
            value: node.has_ipv4 ? t('account.node.available') : t('account.node.notAvailable'),
          },
          {
            id: 'ipv6',
            term: t('account.node.ipv6'),
            value: node.has_ipv6 ? t('account.node.available') : t('account.node.notAvailable'),
          },
        ]}
      />
    </Section>
  );
}

function SettingsSection({ node, onChange }: { node: ContributorNode; onChange: () => void }) {
  const t = useT();
  const router = useRouter();
  const confirm = useConfirm();
  const name = node.display_name || node.name;
  const update = useMutation((api, body: ContributorNodePatch) =>
    api.public.contributor.nodes.update(node.id, body),
  );
  const retire = useMutation((api, erase: boolean) =>
    api.public.contributor.nodes.retire(node.id, erase ? { erase_measurements: true } : undefined),
  );
  const [eraseOnRetire, setEraseOnRetire] = useState(false);

  const apply = async (body: ContributorNodePatch, done: string) => {
    const result = await update.run(body);
    if (result) {
      toast.ok(done);
      onChange();
      return true;
    }
    toast.error(t('ui.error.generic'));
    return false;
  };

  const togglePause = async () => {
    const pausing = !node.paused;
    const confirmed = await confirm({
      title: t(pausing ? 'account.node.pauseConfirm' : 'account.node.resumeConfirm', { name }),
      description: t(pausing ? 'account.node.pauseText' : 'account.node.resumeText'),
      confirmLabel: t(pausing ? 'account.node.pause' : 'account.node.resume'),
    });
    if (!confirmed) return;
    await apply(
      { paused: pausing },
      t(pausing ? 'account.node.pausedDone' : 'account.node.resumedDone'),
    );
  };

  const onRetire = async () => {
    const result = await retire.run(eraseOnRetire);
    if (result) {
      toast.ok(t('account.node.retireDone'));
      router.push('/account');
    } else {
      toast.error(t('ui.error.generic'));
    }
  };

  return (
    <Section title={t('account.node.settingsTitle')}>
      <div className="np-stack">
        <DisplayNameForm
          node={node}
          onSave={(value) => apply({ display_name: value }, t('account.node.saved'))}
        />

        <div className={styles.block}>
          <h3 className={styles.subhead}>{t('account.node.pauseTitle')}</h3>
          <p className={styles.text}>
            {node.paused ? t('account.node.paused') : t('account.node.running')}
          </p>
          <div className={styles.actions}>
            <Button
              variant="secondary"
              onPress={() => void togglePause()}
              isDisabled={update.isPending}
            >
              {node.paused ? t('account.node.resume') : t('account.node.pause')}
            </Button>
          </div>
        </div>

        <VisibilityForm
          node={node}
          busy={update.isPending}
          onApply={async (value) => {
            const confirmed = await confirm({
              title: t('account.node.visibilityConfirm', { name }),
              description: t('account.node.visibilityText'),
              confirmLabel: t('account.node.visibilityApply'),
            });
            if (!confirmed) return false;
            return apply({ public_visibility: value }, t('account.node.visibilityDone'));
          }}
        />

        <LocationForm
          node={node}
          busy={update.isPending}
          onApply={async (location, countryName) => {
            const confirmed = await confirm(
              location
                ? {
                    title: t('account.node.locationConfirm', { name }),
                    description: t('account.node.locationConfirmText', { country: countryName }),
                    confirmLabel: t('account.node.locationApply'),
                  }
                : {
                    title: t('account.node.locationResetConfirm', { name }),
                    description: t('account.node.locationResetText'),
                    confirmLabel: t('account.node.locationReset'),
                  },
            );
            if (!confirmed) return false;
            return apply(
              { location },
              location ? t('account.node.locationDone') : t('account.node.locationResetDone'),
            );
          }}
        />

        <EraseMeasurements node={node} />

        <div className={styles.danger}>
          <h3 className={styles.subhead}>{t('account.node.retireTitle')}</h3>
          <p className={styles.text}>{t('account.node.retireText')}</p>
          <p className={styles.text}>{t('account.node.retireUninstall')}</p>
          <CodeBlock code={UNINSTALL_COMMAND} language="shell" />
          <div className={styles.actions}>
            <Dialog
              title={t('account.node.retireConfirm', { name })}
              description={t('account.node.retireConfirmText')}
              role="alertdialog"
              size="sm"
              onOpenChange={(open) => {
                if (!open) setEraseOnRetire(false);
              }}
              trigger={<Button variant="danger">{t('account.node.retire')}</Button>}
            >
              {(close) => (
                <div className={styles.form}>
                  <Checkbox isSelected={eraseOnRetire} onChange={setEraseOnRetire}>
                    {t('account.node.retireErase')}
                  </Checkbox>
                  <p className={styles.text}>{t('account.node.retireEraseHint')}</p>
                  <div className={styles.actionsEnd}>
                    <Button variant="ghost" onPress={close}>
                      {t('account.node.retireCancel')}
                    </Button>
                    <Button
                      variant="danger"
                      loading={retire.isPending}
                      onPress={() => void onRetire()}
                    >
                      {t('account.node.retire')}
                    </Button>
                  </div>
                </div>
              )}
            </Dialog>
          </div>
        </div>
      </div>
    </Section>
  );
}

/** Deletes what the node measured so far, and shows the state of the newest request. */
function EraseMeasurements({ node }: { node: ContributorNode }) {
  const t = useT();
  const fmt = useFormatters();
  const name = node.display_name || node.name;
  const list = useFreshQuery('me/erasures', (api, signal) => api.public.me.erasures({ signal }));
  const erase = useMutation((api) => api.public.me.eraseNodeMeasurements(node.id));
  const last = latestErasure(list.data, node.id);
  const progress = last ? erasureProgress(last) : null;

  const run = async (close: () => void) => {
    const result = await erase.run(undefined);
    if (result) {
      toast.ok(t('account.node.eraseQueued'));
      close();
      void list.reload();
    }
  };

  return (
    <div className={styles.block}>
      <h3 className={styles.subhead}>{t('account.node.eraseTitle')}</h3>
      <p className={styles.text}>{t('account.node.eraseText')}</p>
      {last && progress ? (
        <div className={styles.actions}>
          <span className={styles.text}>
            {t('account.node.eraseLast', { date: fmt.dateTime(last.created_at) })}
          </span>
          <ErasureStatus entry={last} />
          <span className={styles.text}>
            {t('account.node.eraseTables', progress)}
            {last.status === 'done' ? (
              <>
                {', '}
                {t('account.node.eraseRows', { count: last.rows_deleted })}
              </>
            ) : null}
          </span>
        </div>
      ) : null}
      <div className={styles.actions}>
        <Dialog
          title={t('account.node.eraseConfirm', { name })}
          description={t('account.node.eraseConfirmText')}
          role="alertdialog"
          size="sm"
          onOpenChange={(open) => {
            if (!open) erase.reset();
          }}
          trigger={
            <Button variant="secondary" isDisabled={last ? erasureOpen(last.status) : false}>
              {t('account.node.erase')}
            </Button>
          }
        >
          {(close) => (
            <div className={styles.form}>
              {erase.error ? (
                <Banner tone="crit">{erase.error.problem.detail ?? t('ui.error.generic')}</Banner>
              ) : null}
              <div className={styles.actionsEnd}>
                <Button variant="ghost" onPress={close}>
                  {t('account.node.eraseCancel')}
                </Button>
                <Button variant="danger" loading={erase.isPending} onPress={() => void run(close)}>
                  {t('account.node.erase')}
                </Button>
              </div>
            </div>
          )}
        </Dialog>
      </div>
    </div>
  );
}

function DisplayNameForm({
  node,
  onSave,
}: {
  node: ContributorNode;
  onSave: (value: string) => Promise<boolean>;
}) {
  const t = useT();
  const [value, setValue] = useState(node.display_name);
  const [busy, setBusy] = useState(false);
  const changed = value.trim() !== node.display_name;

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!changed || busy) return;
    setBusy(true);
    await onSave(value.trim());
    setBusy(false);
  };

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      <Input
        label={t('account.node.displayName')}
        description={t('account.node.displayNameHint')}
        value={value}
        onChange={setValue}
        maxLength={60}
        placeholder={node.name}
      />
      <div className={styles.actions}>
        <Button type="submit" variant="secondary" isDisabled={!changed} loading={busy}>
          {t('account.node.save')}
        </Button>
      </div>
    </form>
  );
}

function VisibilityForm({
  node,
  busy,
  onApply,
}: {
  node: ContributorNode;
  busy: boolean;
  onApply: (value: ContributorNode['public_visibility']) => Promise<boolean>;
}) {
  const t = useT();
  const [value, setValue] = useState(node.public_visibility);
  return (
    <div className={styles.block}>
      <RadioGroup<ContributorNode['public_visibility']>
        label={t('account.node.visibilityTitle')}
        value={value}
        onChange={setValue}
        isDisabled={busy}
        options={[
          {
            id: 'aggregate',
            label: t('account.node.visibility.aggregate'),
            description: t('account.node.visibility.aggregateHint'),
          },
          {
            id: 'hidden',
            label: t('account.node.visibility.hidden'),
            description: t('account.node.visibility.hiddenHint'),
          },
        ]}
      />
      <div className={styles.actions}>
        <Button
          variant="secondary"
          isDisabled={value === node.public_visibility || busy}
          onPress={() => {
            void onApply(value).then((ok) => {
              if (!ok) setValue(node.public_visibility);
            });
          }}
        >
          {t('account.node.visibilityApply')}
        </Button>
      </div>
    </div>
  );
}

function LocationForm({
  node,
  busy,
  onApply,
}: {
  node: ContributorNode;
  busy: boolean;
  onApply: (
    location: { country: string; region_name: string; city: string } | null,
    countryName: string,
  ) => Promise<boolean>;
}) {
  const t = useT();
  const fmt = useFormatters();
  const locale = useLocale();
  const items = useMemo(() => countryItems(fmt.countryName, locale), [fmt, locale]);
  const [country, setCountry] = useState<string | null>(node.country);
  const [region, setRegion] = useState(node.region_name);
  const [city, setCity] = useState(node.city);

  const changed =
    country !== node.country || region.trim() !== node.region_name || city.trim() !== node.city;

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!country || !changed || busy) return;
    await onApply(
      { country, region_name: region.trim(), city: city.trim() },
      fmt.countryName(country),
    );
  };

  return (
    <form className={styles.block} onSubmit={(event) => void submit(event)} noValidate>
      <h3 className={styles.subhead}>{t('account.node.locationTitle')}</h3>
      <p className={styles.text}>{t('account.node.locationText')}</p>
      <Combobox
        label={t('account.node.locationCountry')}
        items={items}
        selectedKey={country}
        onSelectionChange={setCountry}
        isRequired
        isDisabled={busy}
      />
      <Input
        label={t('account.node.locationRegion')}
        description={t('account.node.locationOptional')}
        value={region}
        onChange={setRegion}
        maxLength={80}
        isDisabled={busy}
      />
      <Input
        label={t('account.node.locationCity')}
        description={t('account.node.locationOptional')}
        value={city}
        onChange={setCity}
        maxLength={80}
        isDisabled={busy}
      />
      <div className={styles.actions}>
        <Button type="submit" variant="secondary" isDisabled={!country || !changed || busy}>
          {t('account.node.locationApply')}
        </Button>
        {node.location_override ? (
          <Button
            variant="ghost"
            isDisabled={busy}
            onPress={() => void onApply(null, node.country ? fmt.countryName(node.country) : '')}
          >
            {t('account.node.locationReset')}
          </Button>
        ) : null}
      </div>
    </form>
  );
}

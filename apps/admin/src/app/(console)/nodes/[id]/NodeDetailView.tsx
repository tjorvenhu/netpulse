'use client';

import { ArrowLeft } from 'lucide-react';
import { useCallback, useMemo, useState, type ReactNode } from 'react';

import type { AdminNodeDetail, Envelope } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import {
  AsnLabel,
  CountryLabel,
  DataTable,
  DefinitionList,
  ErrorState,
  Freshness,
  Link,
  NodeStatusText,
  NoData,
  PageHeader,
  Section,
  Stat,
  Tabs,
  Tag,
  TimeAgo,
  Value,
  type DataTableColumn,
  type DefinitionItem,
} from '@netpulse/ui';

import styles from '@/components/ops/ops.module.css';
import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import local from './detail.module.css';
import { NodeActions } from './NodeActions';
import { NodeAssignments, NodeCommands, NodeEvents, NodeMeasurements } from './NodeTables';

type TabId = 'overview' | 'trust' | 'config' | 'assignments' | 'measurements' | 'events' | 'commands';
const TABS: TabId[] = ['overview', 'trust', 'config', 'assignments', 'measurements', 'events', 'commands'];

const TRUST_COMPONENTS = ['result_agreement', 'uptime', 'clock_accuracy', 'age', 'identity_stability'] as const;

function isKnownComponent(key: string): key is (typeof TRUST_COMPONENTS)[number] {
  return (TRUST_COMPONENTS as readonly string[]).includes(key);
}

export interface NodeDetailViewProps {
  id: string;
  initial: Envelope<AdminNodeDetail>;
}

export function NodeDetailView({ id, initial }: NodeDetailViewProps) {
  const t = useT();
  const canWrite = useCan('nodes.write');
  const [tab, setTab] = useState<TabId>('overview');
  const [version, setVersion] = useState(0);

  const { data, meta, error, reload } = useQuery(
    `admin/nodes/${id}`,
    (client, signal) => client.admin.nodes.get(id, { signal }),
    { fallbackData: initial, refreshInterval: 30_000 },
  );
  const node = data ?? initial.data;

  const changed = useCallback(() => {
    void reload();
    setVersion((value) => value + 1);
  }, [reload]);

  return (
    <>
      <div>
        <Link href="/nodes" variant="quiet">
          <span className={local.inline}>
            <ArrowLeft aria-hidden="true" size={14} />
            {t('opsNodes.detail.back')}
          </span>
        </Link>
      </div>
      <PageHeader
        title={node.display_name || node.name}
        description={<span className="np-mono">{node.name}</span>}
        demo={meta?.demo}
        meta={
          <span className={local.headerMeta}>
            <NodeStatusText status={node.status} size="sm" />
            {node.paused ? <Tag size="sm" tone="warn">{t('opsNodes.detail.paused')}</Tag> : null}
            <span>{t(`state.health.${node.health}`)}</span>
            <span>{t(`nodes.role.${node.role}`)}</span>
            <span>{t(`state.trust.${node.trust_level}`)}</span>
            <Freshness freshness={meta?.freshness} />
          </span>
        }
        actions={canWrite ? <NodeActions node={node} onChanged={changed} /> : undefined}
      />
      {error && !data ? <ErrorState problem={error.problem} /> : null}
      <Tabs<TabId>
        aria-label={t('opsNodes.detail.tabsLabel')}
        items={TABS.map((entry) => ({ id: entry, label: t(`opsNodes.detail.tabs.${entry}`) }))}
        selectedKey={tab}
        onSelectionChange={setTab}
      >
        {(selected) => (
          <div className={local.tabBody}>
            {selected === 'overview' ? <Overview node={node} /> : null}
            {selected === 'trust' ? <Trust node={node} /> : null}
            {selected === 'config' ? <Configuration node={node} /> : null}
            {selected === 'assignments' ? <NodeAssignments id={id} /> : null}
            {selected === 'measurements' ? <NodeMeasurements id={id} /> : null}
            {selected === 'events' ? <NodeEvents id={id} version={version} /> : null}
            {selected === 'commands' ? <NodeCommands id={id} version={version} /> : null}
          </div>
        )}
      </Tabs>
    </>
  );
}

function text(value: string | null | undefined): ReactNode {
  return value ? value : <NoData />;
}

function Overview({ node }: { node: AdminNodeDetail }) {
  const t = useT();
  const fmt = useFormatters();
  const yesNo = (value: boolean) => (value ? t('opsNodes.yes') : t('opsNodes.no'));

  const identity: DefinitionItem[] = [
    { id: 'name', term: t('opsNodes.detail.fields.name'), value: <span className="np-mono">{node.name}</span> },
    { id: 'display', term: t('opsNodes.detail.fields.displayName'), value: text(node.display_name) },
    { id: 'public', term: t('opsNodes.detail.fields.publicId'), value: <span className="np-mono">{node.public_id}</span> },
    { id: 'role', term: t('opsNodes.detail.fields.role'), value: t(`nodes.role.${node.role}`) },
    { id: 'ownership', term: t('opsNodes.detail.fields.ownership'), value: t(`state.ownership.${node.ownership}`) },
    { id: 'owner', term: t('opsNodes.detail.fields.owner'), value: text(node.owner?.label) },
    {
      id: 'tags',
      term: t('opsNodes.detail.fields.tags'),
      value:
        node.tags.length === 0 ? (
          <span className={styles.quiet}>{t('common.none')}</span>
        ) : (
          <span className={styles.tags}>
            {node.tags.map((tag) => (
              <Tag key={tag} size="sm" mono>
                {tag}
              </Tag>
            ))}
          </span>
        ),
    },
    { id: 'registered', term: t('opsNodes.detail.fields.registered'), value: <TimeAgo at={node.registered_at} /> },
    { id: 'reason', term: t('opsNodes.detail.fields.statusReason'), value: text(node.status_reason) },
  ];

  const coordinates =
    node.latitude !== null && node.longitude !== null ? (
      <span className="np-mono">
        {fmt.decimal(node.latitude, 2)}, {fmt.decimal(node.longitude, 2)}
      </span>
    ) : (
      <NoData />
    );

  const location: DefinitionItem[] = [
    { id: 'country', term: t('opsNodes.detail.fields.country'), value: <CountryLabel code={node.country} /> },
    { id: 'region', term: t('opsNodes.detail.fields.region'), value: text(node.region_name) },
    { id: 'city', term: t('opsNodes.detail.fields.city'), value: text(node.city) },
    { id: 'coordinates', term: t('opsNodes.detail.fields.coordinates'), value: coordinates },
    { id: 'source', term: t('opsNodes.detail.fields.geoSource'), value: text(node.geo_source) },
    { id: 'confidence', term: t('opsNodes.detail.fields.geoConfidence'), value: <Value value={node.geo_confidence} unit="ratio" /> },
    {
      id: 'accuracy',
      term: t('opsNodes.detail.fields.geoAccuracy'),
      value: node.geo_accuracy_km === null ? <NoData /> : `${fmt.integer(node.geo_accuracy_km)} km`,
    },
    { id: 'tz', term: t('opsNodes.detail.fields.timezone'), value: text(node.timezone) },
    {
      id: 'type',
      term: t('opsNodes.detail.fields.networkType'),
      value: `${node.network_type} ${t(`state.networkType.${node.network_type}`)}`,
    },
    {
      id: 'asn',
      term: t('opsNodes.detail.fields.network'),
      value: <AsnLabel asn={node.asn} name={node.as_name} href={node.asn === null ? undefined : `/nodes?asn=${node.asn}`} />,
    },
    { id: 'isp', term: t('opsNodes.detail.fields.isp'), value: text(node.isp) },
    { id: 'ipv4', term: t('opsNodes.detail.fields.ipv4'), value: node.ipv4 ? <span className="np-mono">{node.ipv4}</span> : <NoData /> },
    { id: 'ipv6', term: t('opsNodes.detail.fields.ipv6'), value: node.ipv6 ? <span className="np-mono">{node.ipv6}</span> : <NoData /> },
    { id: 'p4', term: t('opsNodes.detail.fields.prefixV4'), value: node.prefix_v4 ? <span className="np-mono">{node.prefix_v4}</span> : <NoData /> },
    { id: 'p6', term: t('opsNodes.detail.fields.prefixV6'), value: node.prefix_v6 ? <span className="np-mono">{node.prefix_v6}</span> : <NoData /> },
  ];

  const agent: DefinitionItem[] = [
    { id: 'version', term: t('opsNodes.detail.fields.version'), value: <span className="np-mono">{node.agent_version}</span> },
    {
      id: 'update',
      term: t('opsNodes.detail.fields.update'),
      value: node.update.available
        ? t('opsNodes.detail.fields.updateAvailable', { version: node.update.available })
        : t('opsNodes.detail.fields.upToDate'),
    },
    { id: 'channel', term: t('opsNodes.detail.fields.channel'), value: node.update.channel },
    { id: 'auto', term: t('opsNodes.detail.fields.autoUpdate'), value: yesNo(node.update.auto_update) },
    {
      id: 'platform',
      term: t('opsNodes.detail.fields.platform'),
      value: <span className="np-mono">{[node.agent_os, node.agent_arch, node.agent_runtime].filter(Boolean).join(' / ')}</span>,
    },
    { id: 'profile', term: t('opsNodes.detail.fields.profile'), value: text(node.profile) },
    {
      id: 'plan',
      term: t('opsNodes.detail.fields.plan'),
      value: (
        <span className={local.inline}>
          <span className="np-mono">{node.plan_version}</span>
          <Tag size="sm" tone={node.plan_in_sync ? 'neutral' : 'warn'}>
            {node.plan_in_sync ? t('opsNodes.detail.planInSync') : t('opsNodes.detail.planBehind')}
          </Tag>
        </span>
      ),
    },
    { id: 'reported', term: t('opsNodes.detail.fields.planReported'), value: <span className="np-mono">{node.plan_version_reported}</span> },
    { id: 'generated', term: t('opsNodes.detail.fields.planGenerated'), value: <TimeAgo at={node.plan_generated_at} /> },
    { id: 'heartbeat', term: t('opsNodes.detail.fields.heartbeat'), value: <TimeAgo at={node.last_heartbeat_at} /> },
    { id: 'result', term: t('opsNodes.detail.fields.lastResult'), value: <TimeAgo at={node.last_result_at} /> },
    { id: 'online', term: t('opsNodes.detail.fields.onlineSince'), value: <TimeAgo at={node.online_since} /> },
  ];

  const live = node.live;

  return (
    <>
      <Section title={t('opsNodes.detail.live')}>
        <div className={local.stats}>
          <Stat size="sm" label={t('opsNodes.detail.stats.rate')} value={live.measurements_per_min} unit="integer" />
          <Stat size="sm" label={t('opsNodes.detail.stats.errors')} value={live.error_rate} unit="ratio" />
          <Stat size="sm" label={t('opsNodes.detail.stats.cpu')} value={live.cpu_percent} unit="percent" />
          <Stat
            size="sm"
            label={t('opsNodes.detail.stats.memory')}
            value={live.memory_rss_mb === null ? null : live.memory_rss_mb * 1024 * 1024}
            unit="bytes"
          />
          <Stat size="sm" label={t('opsNodes.detail.stats.traffic')} value={live.traffic_bytes_day} unit="bytes" />
          <Stat size="sm" label={t('opsNodes.detail.stats.queue')} value={live.queue_results} unit="integer" />
          <Stat size="sm" label={t('opsNodes.detail.stats.clock')} value={live.clock_offset_ms} unit="ms" />
          <Stat
            size="sm"
            label={t('opsNodes.detail.stats.uptime')}
            value={live.uptime_sec}
            format={(seconds) => fmt.duration(seconds)}
          />
          <Stat size="sm" label={t('opsNodes.detail.stats.assignments')} value={live.assignments} unit="integer" />
        </div>
      </Section>
      <div className={local.columns}>
        <Section title={t('opsNodes.detail.identity')}>
          <DefinitionList items={identity} />
        </Section>
        <Section title={t('opsNodes.detail.location')}>
          <DefinitionList items={location} />
        </Section>
        <Section title={t('opsNodes.detail.agent')}>
          <DefinitionList items={agent} />
        </Section>
        <Section title={t('opsNodes.detail.groups')} count={node.groups.length}>
          {node.groups.length === 0 ? (
            <p className={styles.hint}>{t('opsNodes.detail.noGroups')}</p>
          ) : (
            <span className={styles.tags}>
              {node.groups.map((group) => (
                <Link key={group.id} href={`/groups?group=${encodeURIComponent(group.id)}`}>
                  <Tag size="sm">{group.name}</Tag>
                </Link>
              ))}
            </span>
          )}
        </Section>
      </div>
    </>
  );
}

function Trust({ node }: { node: AdminNodeDetail }) {
  const t = useT();
  const components = Object.entries(node.trust.components);
  return (
    <>
      <div className={local.stats}>
        <Stat label={t('opsNodes.detail.trust.score')} value={node.trust.score} unit="integer" />
        <div>
          <p className={styles.hint}>{t('opsNodes.detail.trust.level')}</p>
          <p>{t(`state.trust.${node.trust.level}`)}</p>
        </div>
        <div>
          <p className={styles.hint}>{t('opsNodes.detail.trust.computed')}</p>
          <p>
            <TimeAgo at={node.trust.computed_at} />
          </p>
        </div>
      </div>
      <Section title={t('opsNodes.detail.trust.components')}>
        {components.length === 0 ? (
          <p className={styles.hint}>{t('opsNodes.detail.trust.noComponents')}</p>
        ) : (
          <ul className={local.trustList} aria-label={t('opsNodes.detail.trust.componentsLabel')}>
            {components.map(([key, value]) => (
              <li key={key} className={local.trustRow}>
                <span>{isKnownComponent(key) ? t(`opsNodes.detail.trust.names.${key}`) : key}</span>
                <span className={local.value}>
                  <Value value={value} unit="ratio" />
                </span>
                <span className={local.bar} aria-hidden="true">
                  <span className={local.barFill} style={{ width: `${Math.max(0, Math.min(1, value)) * 100}%` }} />
                </span>
              </li>
            ))}
          </ul>
        )}
      </Section>
    </>
  );
}

function renderValue(value: unknown, t: ReturnType<typeof useT>): ReactNode {
  if (value === null || value === undefined) return <NoData />;
  if (typeof value === 'boolean') return value ? t('opsNodes.yes') : t('opsNodes.no');
  if (Array.isArray(value)) {
    return (
      <span className={styles.tags}>
        {value.map((entry) => (
          <Tag key={String(entry)} size="sm" mono>
            {String(entry)}
          </Tag>
        ))}
      </span>
    );
  }
  if (typeof value === 'object') return <span className="np-mono">{JSON.stringify(value)}</span>;
  return <span className="np-mono">{String(value)}</span>;
}

interface LimitRow {
  setting: string;
  local: unknown;
  effective: unknown;
}

function Configuration({ node }: { node: AdminNodeDetail }) {
  const t = useT();

  const capabilities: DefinitionItem[] = Object.entries(node.capabilities).map(([key, value]) => ({
    id: key,
    term: <span className="np-mono">{key}</span>,
    value: renderValue(value, t),
  }));
  const missing = Object.entries(node.missing_capabilities);

  const limits = useMemo<LimitRow[]>(() => {
    const keys = [...new Set([...Object.keys(node.local_limits), ...Object.keys(node.effective_limits)])];
    return keys.map((setting) => ({ setting, local: node.local_limits[setting], effective: node.effective_limits[setting] }));
  }, [node.local_limits, node.effective_limits]);

  const limitColumns: DataTableColumn<LimitRow>[] = [
    { id: 'setting', header: t('opsNodes.detail.config.setting'), accessor: (row) => row.setting, mono: true, width: 240 },
    { id: 'local', header: t('opsNodes.detail.config.local'), accessor: () => null, cell: (row) => renderValue(row.local, t), width: 180 },
    { id: 'effective', header: t('opsNodes.detail.config.effective'), accessor: () => null, cell: (row) => renderValue(row.effective, t), width: 180 },
  ];

  type Trace = AdminNodeDetail['policy_trace'][number];
  const traceColumns: DataTableColumn<Trace>[] = [
    { id: 'setting', header: t('opsNodes.detail.config.setting'), accessor: (row) => row.setting, mono: true, width: 240 },
    { id: 'value', header: t('opsNodes.detail.config.value'), accessor: () => null, cell: (row) => renderValue(row.value, t), width: 160 },
    {
      id: 'policy',
      header: t('opsNodes.detail.config.policy'),
      accessor: (row) => row.policy_name,
      cell: (row) =>
        row.policy_id ? (
          <Link href={`/groups?tab=policies&policy=${encodeURIComponent(row.policy_id)}`} variant="quiet">
            {row.policy_name}
          </Link>
        ) : (
          <span className={styles.quiet}>{t('opsNodes.detail.config.builtIn')}</span>
        ),
      width: 280,
    },
    {
      id: 'priority',
      header: t('opsNodes.detail.config.priority'),
      accessor: (row) => row.priority,
      cell: (row) => <Value value={row.priority} unit="integer" />,
      align: 'end',
      width: 100,
    },
  ];

  type Identity = AdminNodeDetail['identities'][number];
  const identityColumns: DataTableColumn<Identity>[] = [
    { id: 'fingerprint', header: t('opsNodes.detail.config.fingerprint'), accessor: (row) => row.fingerprint, mono: true, width: 420 },
    { id: 'created', header: t('opsNodes.detail.config.created'), accessor: (row) => row.created_at, cell: (row) => <TimeAgo at={row.created_at} />, width: 150 },
    { id: 'used', header: t('opsNodes.detail.config.lastUsed'), accessor: (row) => row.last_used_at, cell: (row) => <TimeAgo at={row.last_used_at} />, width: 150 },
    {
      id: 'revoked',
      header: t('opsNodes.detail.config.revoked'),
      accessor: (row) => row.revoked_at,
      cell: (row) => (row.revoked_at ? <TimeAgo at={row.revoked_at} /> : t('opsNodes.detail.config.active')),
      width: 150,
    },
  ];

  type NameEntry = AdminNodeDetail['name_history'][number];
  const nameColumns: DataTableColumn<NameEntry>[] = [
    { id: 'name', header: t('opsNodes.detail.fields.name'), accessor: (row) => row.name, mono: true, width: 240 },
    { id: 'from', header: t('opsNodes.detail.config.from'), accessor: (row) => row.valid_from, cell: (row) => <TimeAgo at={row.valid_from} />, width: 150 },
    {
      id: 'to',
      header: t('opsNodes.detail.config.to'),
      accessor: (row) => row.valid_to,
      cell: (row) => (row.valid_to ? <TimeAgo at={row.valid_to} /> : t('opsNodes.detail.config.current')),
      width: 150,
    },
    { id: 'reason', header: t('opsNodes.detail.config.reason'), accessor: (row) => row.reason, width: 320 },
  ];

  return (
    <>
      <div className={local.columns}>
        <Section title={t('opsNodes.detail.config.capabilities')}>
          <DefinitionList items={capabilities} />
        </Section>
        <Section title={t('opsNodes.detail.config.missing')}>
          {missing.length === 0 ? (
            <p className={styles.hint}>{t('opsNodes.detail.config.noMissing')}</p>
          ) : (
            <DefinitionList
              items={missing.map(([key, reason]) => ({ id: key, term: <span className="np-mono">{key}</span>, value: reason }))}
            />
          )}
        </Section>
      </div>
      <Section title={t('opsNodes.detail.config.limits')}>
        <DataTable
          rows={limits}
          columns={limitColumns}
          getRowId={(row) => row.setting}
          aria-label={t('opsNodes.detail.config.limitsLabel')}
          hideToolbar
        />
      </Section>
      <Section title={t('opsNodes.detail.config.trace')} description={t('opsNodes.detail.config.traceText')}>
        <DataTable
          rows={node.policy_trace}
          columns={traceColumns}
          getRowId={(row) => row.setting}
          aria-label={t('opsNodes.detail.config.traceLabel')}
          hideToolbar
        />
      </Section>
      <Section title={t('opsNodes.detail.config.identities')}>
        <DataTable
          rows={node.identities}
          columns={identityColumns}
          getRowId={(row) => row.id}
          aria-label={t('opsNodes.detail.config.identitiesLabel')}
          hideToolbar
        />
      </Section>
      <Section title={t('opsNodes.detail.config.names')}>
        <DataTable
          rows={node.name_history}
          columns={nameColumns}
          getRowId={(row) => `${row.name}-${row.valid_from}`}
          aria-label={t('opsNodes.detail.config.namesLabel')}
          hideToolbar
        />
      </Section>
    </>
  );
}

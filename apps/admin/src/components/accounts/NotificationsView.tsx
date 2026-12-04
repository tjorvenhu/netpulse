'use client';

import { Ellipsis, Plus, Send, Trash2 } from 'lucide-react';
import { useMemo, useState } from 'react';

import type {
  ChannelConfig,
  Delivery,
  DeliveryListParams,
  Envelope,
  ManageChannel,
  ManageRule,
  ManageRuleFilter,
} from '@netpulse/api-client';
import { useApiClient, useListTable, useQuery } from '@netpulse/api-client/react';
import {
  Button,
  Checkbox,
  DataTable,
  FilterBar,
  IconButton,
  Input,
  Menu,
  PageHeader,
  Select,
  Switch,
  Tabs,
  Tag,
  TimeAgo,
  useToast,
  Value,
  type DataTableColumn,
  type FilterDefinition,
  type MenuEntry,
} from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { ProblemView } from '@/components/work/ProblemView';
import { FormDialog } from '@/components/work/FormDialog';
import { parseAsnList, parseCountryList, parseInteger } from '@/components/work/forms';
import { useAction } from '@/components/work/useAction';
import workStyles from '@/components/work/work.module.css';
import { useT } from '@/i18n/client';

import styles from './accounts.module.css';
import { Mark } from './parts';

type Translate = ReturnType<typeof useT>;
type TabId = 'channels' | 'rules' | 'deliveries';

const KINDS = ['email', 'webhook', 'discord', 'slack', 'matrix'] as const;
const EVENTS = [
  'incident.created',
  'incident.updated',
  'incident.resolved',
  'node.offline',
  'node.online',
  'node.quarantined',
  'platform.problem',
  'platform.problem.resolved',
  'routing.anomaly',
  'agent.release',
  'report.created',
] as const;
const SEVERITIES = ['informational', 'minor', 'moderate', 'major', 'critical'] as const;
const CATEGORIES = [
  'global_internet_outage',
  'regional_internet_outage',
  'isp_outage',
  'cloud_region_outage',
  'datacenter_connectivity',
  'dns_resolver_outage',
  'authoritative_dns_issue',
  'cdn_degradation',
  'routing_anomaly',
  'ipv6_connectivity',
  'ipv4_connectivity',
  'tls_infrastructure',
  'service_outage',
  'elevated_latency',
  'packet_loss',
  'potential_bgp_hijack',
  'measurement_infrastructure',
] as const;
const DIGESTS = ['immediate', 'hourly', 'daily'] as const;
const DELIVERY_STATUSES = ['pending', 'sent', 'failed', 'suppressed', 'digested'] as const;

function kindLabel(t: Translate, kind: string): string {
  return t.dynamic(`accounts.notifications.kind.${kind}`, undefined, kind);
}

function eventLabel(t: Translate, event: string): string {
  if (event === 'channel.test') return t('accounts.notifications.deliveries.testEvent');
  return t.dynamic(
    `accounts.notifications.rules.event.${event.replaceAll('.', '_')}`,
    undefined,
    event,
  );
}

function duration(t: Translate, seconds: number): string {
  if (seconds % 3600 === 0)
    return t('accounts.notifications.rules.hours', { count: seconds / 3600 });
  if (seconds % 60 === 0) return t('accounts.notifications.rules.minutes', { count: seconds / 60 });
  return t('accounts.notifications.rules.seconds', { count: seconds });
}

export interface NotificationsViewProps {
  channels: Envelope<ManageChannel[]> | undefined;
  rules: Envelope<ManageRule[]> | undefined;
  deliveries: Envelope<Delivery[]> | undefined;
}

/** Platform notifications: channels with a test message, rules with filters, recent deliveries. */
export function NotificationsView(props: NotificationsViewProps) {
  const t = useT();
  const canWrite = useCan('notifications.write');
  const [tab, setTab] = useState<TabId>('channels');
  const channels = useQuery<ManageChannel[]>(
    'admin/notifications/channels',
    (api, signal) => api.admin.notifications.channels.list({ signal }),
    {
      fallbackData: props.channels,
    },
  );
  const rules = useQuery<ManageRule[]>(
    'admin/notifications/rules',
    (api, signal) => api.admin.notifications.rules.list(undefined, { signal }),
    {
      fallbackData: props.rules,
    },
  );
  const [creatingChannel, setCreatingChannel] = useState(false);
  const [creatingRule, setCreatingRule] = useState(false);

  const reloadAll = () => {
    void channels.reload();
    void rules.reload();
  };

  const action = !canWrite ? null : tab === 'channels' ? (
    <Button variant="primary" iconStart={<Plus />} onPress={() => setCreatingChannel(true)}>
      {t('accounts.notifications.channels.create')}
    </Button>
  ) : tab === 'rules' ? (
    <Button
      variant="primary"
      iconStart={<Plus />}
      onPress={() => setCreatingRule(true)}
      isDisabled={(channels.data ?? []).length === 0}
    >
      {t('accounts.notifications.rules.create')}
    </Button>
  ) : null;

  return (
    <>
      <PageHeader
        title={t('routes.notifications.title')}
        description={t('routes.notifications.description')}
        actions={action}
        demo={channels.meta?.demo}
      />
      <p className={workStyles.note}>{t('accounts.notifications.intro')}</p>
      <Tabs<TabId>
        aria-label={t('accounts.notifications.tabsLabel')}
        items={(['channels', 'rules', 'deliveries'] as const).map((id) => ({
          id,
          label: t(`accounts.notifications.tabs.${id}`),
        }))}
        selectedKey={tab}
        onSelectionChange={setTab}
      >
        {(key) =>
          key === 'channels' ? (
            channels.error && !channels.data ? (
              <ProblemView problem={channels.error.problem} />
            ) : (
              <ChannelsTable
                channels={channels.data ?? []}
                loading={channels.isLoading}
                onChanged={reloadAll}
              />
            )
          ) : key === 'rules' ? (
            rules.error && !rules.data ? (
              <ProblemView problem={rules.error.problem} />
            ) : (
              <RulesTable
                rules={rules.data ?? []}
                channels={channels.data ?? []}
                loading={rules.isLoading}
                onChanged={reloadAll}
              />
            )
          ) : (
            <DeliveriesTable initial={props.deliveries} channels={channels.data ?? []} />
          )
        }
      </Tabs>
      {canWrite ? (
        <>
          <ChannelDialog
            isOpen={creatingChannel}
            onOpenChange={setCreatingChannel}
            channel={null}
            onDone={reloadAll}
          />
          {creatingRule ? (
            <RuleDialog
              rule={null}
              channels={channels.data ?? []}
              onClose={() => setCreatingRule(false)}
              onDone={reloadAll}
            />
          ) : null}
        </>
      ) : null}
    </>
  );
}

// ---------------------------------------------------------------------------
// Channels
// ---------------------------------------------------------------------------

function ChannelsTable({
  channels,
  loading,
  onChanged,
}: {
  channels: ManageChannel[];
  loading: boolean;
  onChanged: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const toast = useToast();
  const canWrite = useCan('notifications.write');
  const [editing, setEditing] = useState<ManageChannel | null>(null);
  const [testing, setTesting] = useState<string | null>(null);

  const columns = useMemo<DataTableColumn<ManageChannel>[]>(() => {
    const test = async (channel: ManageChannel) => {
      setTesting(channel.id);
      const result = await act(() => api.admin.notifications.channels.test(channel.id), {
        failure: t('accounts.notifications.channels.testFailed'),
      });
      setTesting(null);
      if (!result.ok) return;
      const outcome = result.envelope.data;
      if (outcome.sent)
        toast.ok(t('accounts.notifications.channels.testSent', { name: channel.name }));
      else
        toast.error(
          t('accounts.notifications.channels.testRefused', { name: channel.name }),
          outcome.error || undefined,
        );
      onChanged();
    };
    const toggle = async (channel: ManageChannel) => {
      const result = await act(
        () => api.admin.notifications.channels.update(channel.id, { enabled: !channel.enabled }),
        {
          success: channel.enabled
            ? t('accounts.notifications.channels.turnedOff')
            : t('accounts.notifications.channels.turnedOn'),
          failure: t('accounts.notifications.channels.failed'),
        },
      );
      if (result.ok) onChanged();
    };
    const remove = async (channel: ManageChannel) => {
      const result = await act(() => api.admin.notifications.channels.remove(channel.id), {
        confirm: {
          title: t('accounts.notifications.channels.removeTitle', { name: channel.name }),
          description: t('accounts.notifications.channels.removeText'),
          confirmLabel: t('accounts.notifications.channels.remove'),
          tone: 'danger',
        },
        success: t('accounts.notifications.channels.removed'),
        failure: t('accounts.notifications.channels.failed'),
      });
      if (result.ok) onChanged();
    };
    const menu = (channel: ManageChannel): MenuEntry[] => [
      { id: 'edit', label: t('common.edit'), onAction: () => setEditing(channel) },
      {
        id: 'toggle',
        label: channel.enabled
          ? t('accounts.notifications.channels.disable')
          : t('accounts.notifications.channels.enable'),
        onAction: () => void toggle(channel),
      },
      { type: 'separator', id: 's' },
      {
        id: 'delete',
        label: t('accounts.notifications.channels.remove'),
        icon: <Trash2 aria-hidden="true" />,
        danger: true,
        onAction: () => void remove(channel),
      },
    ];
    return [
      {
        id: 'name',
        header: t('accounts.notifications.channels.columns.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 200,
      },
      {
        id: 'kind',
        header: t('accounts.notifications.channels.columns.kind'),
        accessor: (row) => row.kind,
        cell: (row) => <Tag size="sm">{kindLabel(t, row.kind)}</Tag>,
        width: 110,
      },
      {
        id: 'target',
        header: t('accounts.notifications.channels.columns.target'),
        accessor: (row) => row.config_summary,
        cell: (row) =>
          row.config_readable ? (
            <span className="np-mono">{row.config_summary}</span>
          ) : (
            <Mark kind="crit" label={t('accounts.notifications.channels.unreadable')} />
          ),
        width: 230,
      },
      {
        id: 'enabled',
        header: t('accounts.notifications.channels.columns.state'),
        accessor: (row) => row.enabled,
        cell: (row) =>
          row.enabled ? (
            <Mark kind="on" label={t('accounts.notifications.channels.enabled')} />
          ) : (
            <Mark kind="off" label={t('accounts.notifications.channels.disabledState')} />
          ),
        width: 90,
      },
      {
        id: 'verified',
        header: t('accounts.notifications.channels.columns.verified'),
        accessor: (row) => row.verified_at,
        cell: (row) =>
          row.verified_at ? (
            <Mark kind="ok" label={t('accounts.notifications.channels.verifiedYes')} />
          ) : (
            <Mark kind="warn" label={t('accounts.notifications.channels.verifiedNo')} />
          ),
        width: 140,
      },
      {
        id: 'last_success_at',
        header: t('accounts.notifications.channels.columns.lastSuccess'),
        accessor: (row) => row.last_success_at,
        cell: (row) =>
          row.last_success_at ? (
            <TimeAgo at={row.last_success_at} />
          ) : (
            <span className={workStyles.quiet}>{t('accounts.never')}</span>
          ),
        width: 140,
      },
      {
        id: 'last_error',
        header: t('accounts.notifications.channels.columns.lastError'),
        accessor: (row) => row.last_error,
        cell: (row) =>
          row.last_error ? (
            row.last_error
          ) : (
            <span className={workStyles.quiet}>{t('common.none')}</span>
          ),
        width: 240,
      },
      ...(canWrite
        ? [
            {
              id: 'actions',
              header: t('work.actions'),
              hideable: false,
              resizable: false,
              width: 96,
              cell: (row: ManageChannel) => (
                <span className={workStyles.cellActions}>
                  <IconButton
                    label={t('accounts.notifications.channels.test')}
                    size="sm"
                    isDisabled={testing !== null || !row.config_readable}
                    onPress={() => void test(row)}
                  >
                    <Send />
                  </IconButton>
                  <Menu
                    aria-label={t('accounts.notifications.channels.actions', { name: row.name })}
                    items={menu(row)}
                    trigger={
                      <IconButton
                        label={t('accounts.notifications.channels.actions', { name: row.name })}
                        size="sm"
                      >
                        <Ellipsis />
                      </IconButton>
                    }
                  />
                </span>
              ),
            } satisfies DataTableColumn<ManageChannel>,
          ]
        : []),
    ];
  }, [t, act, api, toast, canWrite, onChanged, testing]);

  return (
    <>
      <DataTable
        rows={channels}
        loading={loading}
        columns={columns}
        getRowId={(row) => row.id}
        aria-label={t('accounts.notifications.channels.list')}
        storageKey="admin.notification-channels"
        hideToolbar
        emptyTitle={t('accounts.notifications.channels.empty')}
        emptyDescription={t('accounts.notifications.channels.emptyText')}
      />
      {canWrite && editing ? (
        <ChannelDialog
          key={editing.id}
          isOpen
          onOpenChange={(open) => (open ? undefined : setEditing(null))}
          channel={editing}
          onDone={onChanged}
        />
      ) : null}
    </>
  );
}

interface ChannelDialogProps {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  /** Null creates a channel. */
  channel: ManageChannel | null;
  onDone: () => void;
}

function ChannelDialog({ isOpen, onOpenChange, channel, onDone }: ChannelDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const [name, setName] = useState(channel?.name ?? '');
  const [kind, setKind] = useState<string>(channel?.kind ?? 'email');
  const [enabled, setEnabled] = useState(channel?.enabled ?? true);
  const [replace, setReplace] = useState(channel === null || !channel.config_readable);
  const [config, setConfig] = useState<ChannelConfig>({});
  const set = (key: keyof ChannelConfig) => (value: string) =>
    setConfig((current) => ({ ...current, [key]: value }));

  const configComplete =
    kind === 'email'
      ? Boolean(config.address?.trim())
      : kind === 'matrix'
        ? Boolean(
            config.homeserver?.trim() && config.room_id?.trim() && config.access_token?.trim(),
          )
        : Boolean(config.url?.trim());
  const canSubmit = name.trim() !== '' && (!replace || configComplete);

  const cleanConfig = (): ChannelConfig => {
    if (kind === 'email') return { address: config.address?.trim() ?? '' };
    if (kind === 'matrix') {
      return {
        homeserver: config.homeserver?.trim() ?? '',
        room_id: config.room_id?.trim() ?? '',
        access_token: config.access_token?.trim() ?? '',
      };
    }
    if (kind === 'webhook') return { url: config.url?.trim() ?? '', secret: config.secret ?? '' };
    return { url: config.url?.trim() ?? '' };
  };

  const submit = async () => {
    if (channel === null) {
      await api.admin.notifications.channels.create({
        name: name.trim(),
        kind,
        config: cleanConfig(),
        enabled,
      });
      toast.ok(t('accounts.notifications.channels.created'));
      setName('');
      setConfig({});
    } else {
      const patch: { name?: string; enabled?: boolean; config?: ChannelConfig } = {};
      if (name.trim() !== channel.name) patch.name = name.trim();
      if (enabled !== channel.enabled) patch.enabled = enabled;
      if (replace) patch.config = cleanConfig();
      if (Object.keys(patch).length > 0)
        await api.admin.notifications.channels.update(channel.id, patch);
      toast.ok(t('accounts.notifications.channels.saved'));
    }
    onDone();
  };

  return (
    <FormDialog
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title={
        channel === null
          ? t('accounts.notifications.channels.createTitle')
          : t('accounts.notifications.channels.editTitle', { name: channel.name })
      }
      description={channel === null ? t('accounts.notifications.channels.createText') : undefined}
      submitLabel={
        channel === null ? t('accounts.notifications.channels.create') : t('common.save')
      }
      onSubmit={submit}
      canSubmit={canSubmit}
    >
      {(errors) => (
        <>
          <div className={workStyles.row}>
            <Input
              label={t('accounts.notifications.channels.name')}
              value={name}
              onChange={setName}
              maxLength={80}
              isRequired
              errorMessage={errors.name}
            />
            <Select
              label={t('accounts.notifications.channels.kindField')}
              items={KINDS.map((id) => ({ id, label: kindLabel(t, id) }))}
              selectedKey={kind}
              onSelectionChange={(value) => {
                setKind(value);
                setConfig({});
              }}
              isDisabled={channel !== null}
              errorMessage={errors.kind}
              fullWidth
            />
          </div>
          {channel !== null ? (
            <Checkbox
              isSelected={replace}
              onChange={setReplace}
              isDisabled={!channel.config_readable}
            >
              {t('accounts.notifications.channels.replaceConfig')}
            </Checkbox>
          ) : null}
          {channel !== null && replace ? (
            <p className={styles.fieldHint}>
              {channel.config_readable
                ? t('accounts.notifications.channels.configHint')
                : t('accounts.notifications.channels.unreadableHint')}
            </p>
          ) : null}
          {replace ? (
            kind === 'email' ? (
              <Input
                label={t('accounts.notifications.channels.address')}
                type="email"
                value={config.address ?? ''}
                onChange={set('address')}
                isRequired
                errorMessage={errors['config.address']}
              />
            ) : kind === 'matrix' ? (
              <>
                <Input
                  label={t('accounts.notifications.channels.homeserver')}
                  type="url"
                  value={config.homeserver ?? ''}
                  onChange={set('homeserver')}
                  placeholder="https://"
                  mono
                  isRequired
                  errorMessage={errors['config.homeserver']}
                />
                <div className={workStyles.row}>
                  <Input
                    label={t('accounts.notifications.channels.roomId')}
                    description={t('accounts.notifications.channels.roomIdHint')}
                    value={config.room_id ?? ''}
                    onChange={set('room_id')}
                    mono
                    isRequired
                    errorMessage={errors['config.room_id']}
                  />
                  <Input
                    label={t('accounts.notifications.channels.accessToken')}
                    type="password"
                    value={config.access_token ?? ''}
                    onChange={set('access_token')}
                    autoComplete="off"
                    isRequired
                    errorMessage={errors['config.access_token']}
                  />
                </div>
              </>
            ) : (
              <>
                <Input
                  label={t('accounts.notifications.channels.url')}
                  description={t('accounts.notifications.channels.urlHint')}
                  type="url"
                  value={config.url ?? ''}
                  onChange={set('url')}
                  placeholder="https://"
                  mono
                  isRequired
                  errorMessage={errors['config.url']}
                />
                {kind === 'webhook' ? (
                  <Input
                    label={t('accounts.notifications.channels.secret')}
                    description={t('accounts.notifications.channels.secretHint')}
                    type="password"
                    value={config.secret ?? ''}
                    onChange={set('secret')}
                    autoComplete="off"
                    isRequired={channel === null}
                    maxLength={256}
                    errorMessage={errors['config.secret']}
                  />
                ) : null}
              </>
            )
          ) : null}
          <Switch
            isSelected={enabled}
            onChange={setEnabled}
            description={t('accounts.notifications.channels.enabledHint')}
          >
            {t('accounts.notifications.channels.enabledField')}
          </Switch>
        </>
      )}
    </FormDialog>
  );
}

// ---------------------------------------------------------------------------
// Rules
// ---------------------------------------------------------------------------

function filterSummary(t: Translate, filter: ManageRuleFilter): string {
  const parts: string[] = [];
  if (filter.min_severity) {
    parts.push(
      t('accounts.notifications.rules.minSeverity', {
        severity: t.dynamic(
          `state.severity.${filter.min_severity}`,
          undefined,
          filter.min_severity,
        ),
      }),
    );
  }
  if (filter.categories.length === 1) {
    parts.push(
      t.dynamic(
        `state.category.${filter.categories[0] ?? ''}`,
        undefined,
        filter.categories[0] ?? '',
      ),
    );
  } else if (filter.categories.length > 1) {
    parts.push(
      t('accounts.notifications.rules.categoriesCount', { count: filter.categories.length }),
    );
  }
  if (filter.countries.length > 0)
    parts.push(t('accounts.notifications.rules.countries', { list: filter.countries.join(', ') }));
  if (filter.asns.length > 0) {
    parts.push(
      t('accounts.notifications.rules.asns', {
        list: filter.asns.map((asn) => `AS${asn}`).join(', '),
      }),
    );
  }
  if (filter.providers.length > 0)
    parts.push(t('accounts.notifications.rules.providers', { list: filter.providers.join(', ') }));
  return parts.length > 0 ? parts.join('. ') : t('accounts.notifications.rules.noFilter');
}

interface RulesTableProps {
  rules: ManageRule[];
  channels: ManageChannel[];
  loading: boolean;
  onChanged: () => void;
}

function RulesTable({ rules, channels, loading, onChanged }: RulesTableProps) {
  const t = useT();
  const api = useApiClient();
  const act = useAction();
  const canWrite = useCan('notifications.write');
  const [editing, setEditing] = useState<ManageRule | null>(null);
  const channelName = useMemo(
    () => new Map(channels.map((channel) => [channel.id, channel.name])),
    [channels],
  );

  const columns = useMemo<DataTableColumn<ManageRule>[]>(() => {
    const toggle = async (rule: ManageRule) => {
      const result = await act(
        () => api.admin.notifications.rules.update(rule.id, { enabled: !rule.enabled }),
        {
          success: rule.enabled
            ? t('accounts.notifications.rules.paused')
            : t('accounts.notifications.rules.activated'),
          failure: t('accounts.notifications.rules.failed'),
        },
      );
      if (result.ok) onChanged();
    };
    const remove = async (rule: ManageRule) => {
      const result = await act(() => api.admin.notifications.rules.remove(rule.id), {
        confirm: {
          title: t('accounts.notifications.rules.removeTitle', { name: rule.name }),
          description: t('accounts.notifications.rules.removeText'),
          confirmLabel: t('accounts.notifications.rules.remove'),
          tone: 'danger',
        },
        success: t('accounts.notifications.rules.removed'),
        failure: t('accounts.notifications.rules.failed'),
      });
      if (result.ok) onChanged();
    };
    return [
      {
        id: 'name',
        header: t('accounts.notifications.rules.columns.name'),
        accessor: (row) => row.name,
        hideable: false,
        width: 220,
      },
      {
        id: 'channel',
        header: t('accounts.notifications.rules.columns.channel'),
        accessor: (row) => channelName.get(row.channel_id) ?? null,
        cell: (row) =>
          channelName.get(row.channel_id) ?? (
            <span className={workStyles.quiet}>
              {t('accounts.notifications.rules.unknownChannel')}
            </span>
          ),
        width: 180,
      },
      {
        id: 'events',
        header: t('accounts.notifications.rules.columns.events'),
        accessor: (row) => row.filter.events.join(' '),
        cell: (row) =>
          row.filter.events.length === 0 ? (
            <span className={workStyles.quiet}>{t('accounts.notifications.rules.allEvents')}</span>
          ) : (
            <span className={styles.tags}>
              {row.filter.events.map((event) => (
                <Tag key={event} size="sm">
                  {eventLabel(t, event)}
                </Tag>
              ))}
            </span>
          ),
        width: 280,
      },
      {
        id: 'filter',
        header: t('accounts.notifications.rules.columns.filter'),
        accessor: (row) => filterSummary(t, row.filter),
        width: 260,
      },
      {
        id: 'cooldown',
        header: t('accounts.notifications.rules.columns.cooldown'),
        accessor: (row) => row.cooldown_sec,
        cell: (row) => duration(t, row.cooldown_sec),
        align: 'end',
        width: 130,
      },
      {
        id: 'digest',
        header: t('accounts.notifications.rules.columns.digest'),
        accessor: (row) => row.digest,
        cell: (row) =>
          t.dynamic(`accounts.notifications.rules.digest.${row.digest}`, undefined, row.digest),
        width: 170,
      },
      {
        id: 'enabled',
        header: t('accounts.notifications.rules.columns.state'),
        accessor: (row) => row.enabled,
        cell: (row) =>
          row.enabled ? (
            <Mark kind="on" label={t('accounts.notifications.rules.on')} />
          ) : (
            <Mark kind="off" label={t('accounts.notifications.rules.off')} />
          ),
        width: 110,
      },
      ...(canWrite
        ? [
            {
              id: 'actions',
              header: t('work.actions'),
              hideable: false,
              resizable: false,
              width: 64,
              cell: (row: ManageRule) => (
                <span className={workStyles.cellActions}>
                  <Menu
                    aria-label={t('accounts.notifications.rules.actions', { name: row.name })}
                    items={[
                      { id: 'edit', label: t('common.edit'), onAction: () => setEditing(row) },
                      {
                        id: 'toggle',
                        label: row.enabled
                          ? t('accounts.notifications.rules.disable')
                          : t('accounts.notifications.rules.enable'),
                        onAction: () => void toggle(row),
                      },
                      { type: 'separator', id: 's' },
                      {
                        id: 'delete',
                        label: t('accounts.notifications.rules.remove'),
                        icon: <Trash2 aria-hidden="true" />,
                        danger: true,
                        onAction: () => void remove(row),
                      },
                    ]}
                    trigger={
                      <IconButton
                        label={t('accounts.notifications.rules.actions', { name: row.name })}
                        size="sm"
                      >
                        <Ellipsis />
                      </IconButton>
                    }
                  />
                </span>
              ),
            } satisfies DataTableColumn<ManageRule>,
          ]
        : []),
    ];
  }, [t, act, api, canWrite, channelName, onChanged]);

  return (
    <>
      <DataTable
        rows={rules}
        loading={loading}
        columns={columns}
        getRowId={(row) => row.id}
        aria-label={t('accounts.notifications.rules.list')}
        storageKey="admin.notification-rules"
        hideToolbar
        onRowAction={canWrite ? setEditing : undefined}
        emptyTitle={t('accounts.notifications.rules.empty')}
        emptyDescription={
          channels.length === 0 ? t('accounts.notifications.rules.emptyText') : undefined
        }
      />
      {canWrite && editing ? (
        <RuleDialog
          key={editing.id}
          rule={editing}
          channels={channels}
          onClose={() => setEditing(null)}
          onDone={onChanged}
        />
      ) : null}
    </>
  );
}

interface RuleDialogProps {
  /** Null creates a rule. */
  rule: ManageRule | null;
  channels: ManageChannel[];
  onClose: () => void;
  onDone: () => void;
}

function toggleIn(list: string[], value: string, on: boolean): string[] {
  return on ? [...list, value] : list.filter((entry) => entry !== value);
}

function RuleDialog({ rule, channels, onClose, onDone }: RuleDialogProps) {
  const t = useT();
  const api = useApiClient();
  const toast = useToast();
  const filter = rule?.filter;
  const [name, setName] = useState(rule?.name ?? '');
  const [channelId, setChannelId] = useState(rule?.channel_id ?? channels[0]?.id ?? '');
  const [events, setEvents] = useState<string[]>(filter?.events ?? []);
  const [severity, setSeverity] = useState<string>(filter?.min_severity ?? 'any');
  const [categories, setCategories] = useState<string[]>(filter?.categories ?? []);
  const [countries, setCountries] = useState((filter?.countries ?? []).join(', '));
  const [asns, setAsns] = useState((filter?.asns ?? []).map((asn) => `AS${asn}`).join(', '));
  const [providers, setProviders] = useState((filter?.providers ?? []).join(', '));
  const [cooldown, setCooldown] = useState(String(rule?.cooldown_sec ?? 900));
  const [digest, setDigest] = useState<string>(rule?.digest ?? 'immediate');
  const [enabled, setEnabled] = useState(rule?.enabled ?? true);

  const countryList = parseCountryList(countries);
  const asnList = parseAsnList(asns);
  const cooldownValue = parseInteger(cooldown, 60, 86400);
  const extraEvents = events.filter((event) => !(EVENTS as readonly string[]).includes(event));
  const valid =
    name.trim() !== '' &&
    channelId !== '' &&
    countryList !== null &&
    asnList !== null &&
    cooldownValue !== null;

  const submit = async () => {
    if (countryList === null || asnList === null || cooldownValue === null) return;
    const nextFilter: ManageRuleFilter = {
      events,
      categories,
      countries: countryList,
      asns: asnList,
      providers: providers
        .split(',')
        .map((entry) => entry.trim())
        .filter((entry) => entry !== ''),
      ...(severity !== 'any' ? { min_severity: severity } : {}),
    };
    const body = {
      name: name.trim(),
      channel_id: channelId,
      filter: nextFilter,
      cooldown_sec: cooldownValue,
      digest,
      enabled,
    };
    if (rule === null) {
      await api.admin.notifications.rules.create(body);
      toast.ok(t('accounts.notifications.rules.created'));
    } else {
      await api.admin.notifications.rules.update(rule.id, body);
      toast.ok(t('accounts.notifications.rules.saved'));
    }
    onDone();
  };

  return (
    <FormDialog
      isOpen
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={
        rule === null
          ? t('accounts.notifications.rules.createTitle')
          : t('accounts.notifications.rules.editTitle', { name: rule.name })
      }
      submitLabel={rule === null ? t('accounts.notifications.rules.create') : t('common.save')}
      onSubmit={submit}
      canSubmit={valid}
      size="lg"
    >
      {(errors) => (
        <>
          <div className={workStyles.row}>
            <Input
              label={t('accounts.notifications.rules.name')}
              value={name}
              onChange={setName}
              maxLength={80}
              isRequired
              errorMessage={errors.name}
            />
            <Select
              label={t('accounts.notifications.rules.channel')}
              items={channels.map((channel) => ({
                id: channel.id,
                label: `${channel.name} (${kindLabel(t, channel.kind)})`,
              }))}
              selectedKey={channelId}
              onSelectionChange={setChannelId}
              isRequired
              errorMessage={errors.channel_id}
              fullWidth
            />
          </div>
          <fieldset className={styles.choices}>
            <legend>{t('accounts.notifications.rules.events')}</legend>
            {[...EVENTS, ...extraEvents].map((event) => (
              <Checkbox
                key={event}
                isSelected={events.includes(event)}
                onChange={(on) => setEvents((list) => toggleIn(list, event, on))}
              >
                {eventLabel(t, event)}
              </Checkbox>
            ))}
          </fieldset>
          <p className={styles.fieldHint}>
            {errors['filter.events'] ?? t('accounts.notifications.rules.eventsHint')}
          </p>
          <div className={workStyles.row}>
            <Select
              label={t('accounts.notifications.rules.severity')}
              items={[
                { id: 'any', label: t('accounts.notifications.rules.anySeverity') },
                ...SEVERITIES.map((id) => ({ id, label: t(`state.severity.${id}`) })),
              ]}
              selectedKey={severity}
              onSelectionChange={setSeverity}
              errorMessage={errors['filter.min_severity']}
              fullWidth
            />
            <Select
              label={t('accounts.notifications.rules.digestField')}
              items={DIGESTS.map((id) => ({
                id,
                label: t(`accounts.notifications.rules.digest.${id}`),
              }))}
              selectedKey={digest}
              onSelectionChange={setDigest}
              errorMessage={errors.digest}
              fullWidth
            />
            <Input
              label={t('accounts.notifications.rules.cooldownField')}
              description={t('accounts.notifications.rules.cooldownHint')}
              value={cooldown}
              onChange={setCooldown}
              inputMode="numeric"
              errorMessage={
                errors.cooldown_sec ??
                (cooldownValue === null
                  ? t('work.invalidNumber', { min: 60, max: 86400 })
                  : undefined)
              }
            />
          </div>
          <fieldset className={styles.choices}>
            <legend>{t('accounts.notifications.rules.categories')}</legend>
            {CATEGORIES.map((category) => (
              <Checkbox
                key={category}
                isSelected={categories.includes(category)}
                onChange={(on) => setCategories((list) => toggleIn(list, category, on))}
              >
                {t(`state.category.${category}`)}
              </Checkbox>
            ))}
          </fieldset>
          <p className={styles.fieldHint}>
            {errors['filter.categories'] ?? t('accounts.notifications.rules.categoriesHint')}
          </p>
          <div className={workStyles.row}>
            <Input
              label={t('accounts.notifications.rules.countriesField')}
              description={t('accounts.notifications.rules.countriesHint')}
              value={countries}
              onChange={setCountries}
              mono
              errorMessage={
                errors['filter.countries'] ??
                (countryList === null ? t('work.invalidList') : undefined)
              }
            />
            <Input
              label={t('accounts.notifications.rules.asnsField')}
              description={t('accounts.notifications.rules.asnsHint')}
              value={asns}
              onChange={setAsns}
              mono
              errorMessage={
                errors['filter.asns'] ?? (asnList === null ? t('work.invalidList') : undefined)
              }
            />
          </div>
          <Input
            label={t('accounts.notifications.rules.providersField')}
            description={t('accounts.notifications.rules.providersHint')}
            value={providers}
            onChange={setProviders}
            errorMessage={errors['filter.providers']}
          />
          <Switch isSelected={enabled} onChange={setEnabled}>
            {t('accounts.notifications.rules.enabledField')}
          </Switch>
          {errors.filter ? <p className={styles.fieldHint}>{errors.filter}</p> : null}
        </>
      )}
    </FormDialog>
  );
}

// ---------------------------------------------------------------------------
// Deliveries
// ---------------------------------------------------------------------------

function deliveryMark(status: string): 'ok' | 'crit' | 'pending' | 'off' | 'bundled' {
  if (status === 'sent') return 'ok';
  if (status === 'failed') return 'crit';
  if (status === 'pending') return 'pending';
  if (status === 'digested') return 'bundled';
  return 'off';
}

/** The order of the server without ?sort=: newest deliveries first. */
const DELIVERY_DEFAULT_SORT = { id: 'created_at', desc: true };

function DeliveriesTable({
  initial,
  channels,
}: {
  initial: Envelope<Delivery[]> | undefined;
  channels: ManageChannel[];
}) {
  const t = useT();
  const [filters, setFilters] = useState<Record<string, string[]>>({});
  const channelName = useMemo(
    () => new Map(channels.map((channel) => [channel.id, channel.name])),
    [channels],
  );
  const params = useMemo(
    () => ({ status: filters.status, channel: filters.channel?.[0] }),
    [filters],
  );
  const { table } = useListTable(
    'admin/notifications/deliveries',
    (client, request, signal) =>
      client.admin.notifications.deliveries(
        {
          ...params,
          cursor: request.cursor,
          limit: request.limit,
          sort: request.sort as DeliveryListParams['sort'],
        },
        { signal },
      ),
    { initial, params, defaultSort: DELIVERY_DEFAULT_SORT },
  );

  const filterDefs = useMemo<FilterDefinition[]>(
    () => [
      {
        id: 'status',
        label: t('accounts.notifications.deliveries.filters.status'),
        options: DELIVERY_STATUSES.map((id) => ({
          id,
          label: t(`accounts.notifications.deliveries.status.${id}`),
        })),
      },
      {
        id: 'channel',
        label: t('accounts.notifications.deliveries.filters.channel'),
        multiple: false,
        options: channels.map((channel) => ({ id: channel.id, label: channel.name })),
      },
    ],
    [t, channels],
  );

  const columns = useMemo<DataTableColumn<Delivery>[]>(
    () => [
      {
        id: 'created_at',
        sortable: true,
        header: t('accounts.notifications.deliveries.columns.created'),
        accessor: (row) => row.created_at,
        cell: (row) => <TimeAgo at={row.created_at} />,
        width: 140,
      },
      {
        id: 'channel',
        header: t('accounts.notifications.deliveries.columns.channel'),
        accessor: (row) => channelName.get(row.channel_id) ?? null,
        cell: (row) =>
          channelName.get(row.channel_id) ?? (
            <span className={workStyles.quiet}>
              {t('accounts.notifications.rules.unknownChannel')}
            </span>
          ),
        width: 170,
      },
      {
        id: 'event',
        sortable: true,
        sortKey: 'event_type',
        header: t('accounts.notifications.deliveries.columns.event'),
        accessor: (row) => row.event_type,
        cell: (row) => eventLabel(t, row.event_type),
        width: 170,
      },
      {
        id: 'subject',
        sortable: true,
        header: t('accounts.notifications.deliveries.columns.subject'),
        accessor: (row) => row.subject,
        width: 320,
      },
      {
        id: 'status',
        sortable: true,
        header: t('accounts.notifications.deliveries.columns.status'),
        accessor: (row) => row.status,
        cell: (row) => (
          <Mark
            kind={deliveryMark(row.status)}
            label={t.dynamic(
              `accounts.notifications.deliveries.status.${row.status}`,
              undefined,
              row.status,
            )}
          />
        ),
        width: 200,
      },
      {
        id: 'attempts',
        sortable: true,
        header: t('accounts.notifications.deliveries.columns.attempts'),
        accessor: (row) => row.attempts,
        cell: (row) => <Value value={row.attempts} />,
        align: 'end',
        width: 90,
      },
      {
        id: 'next_attempt_at',
        header: t('accounts.notifications.deliveries.columns.nextAttempt'),
        accessor: (row) => row.next_attempt_at,
        cell: (row) =>
          row.next_attempt_at ? (
            <TimeAgo at={row.next_attempt_at} />
          ) : (
            <span className={workStyles.quiet}>{t('common.none')}</span>
          ),
        defaultHidden: true,
        width: 140,
      },
      {
        id: 'error',
        header: t('accounts.notifications.deliveries.columns.error'),
        accessor: (row) => row.error,
        cell: (row) =>
          row.error ? row.error : <span className={workStyles.quiet}>{t('common.none')}</span>,
        width: 260,
      },
    ],
    [t, channelName],
  );

  return (
    <>
      <p className={workStyles.note}>{t('accounts.notifications.deliveries.intro')}</p>
      <DataTable
        {...table}
        aria-label={t('accounts.notifications.deliveries.list')}
        columns={columns}
        getRowId={(row) => row.id}
        storageKey="admin.notification-deliveries"
        emptyTitle={t('accounts.notifications.deliveries.empty')}
        toolbar={<FilterBar filters={filterDefs} value={filters} onChange={setFilters} />}
      />
    </>
  );
}

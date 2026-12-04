'use client';

import { Plus } from 'lucide-react';
import { useState, type FormEvent } from 'react';

import { toApiError } from '@netpulse/api-client';
import type {
  ApiError,
  IncidentCategory,
  NotificationChannel,
  NotificationChannelConfig,
  NotificationChannelCreate,
  NotificationChannelKind,
  NotificationChannelUpdate,
  NotificationDigest,
  NotificationRule,
  NotificationRuleCreate,
  NotificationRuleEvent,
  Severity,
} from '@netpulse/api-client';
import { useApiClient, useMutation } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  Checkbox,
  Dialog,
  EmptyState,
  ErrorState,
  Input,
  PageHeader,
  Section,
  Select,
  Skeleton,
  Switch,
  Tag,
  TimeAgo,
  toast,
  useConfirm,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';
import { fieldMessage } from './problems';
import { useFreshQuery } from './useFreshQuery';

const CHANNELS_KEY = 'me/notifications/channels';
const RULES_KEY = 'me/notifications/rules';

const KINDS: NotificationChannelKind[] = ['email', 'webhook', 'discord', 'slack', 'matrix'];
const EVENTS: NotificationRuleEvent[] = ['incident.created', 'incident.resolved'];
const SEVERITIES: Severity[] = ['informational', 'minor', 'moderate', 'major', 'critical'];
const CATEGORIES: IncidentCategory[] = [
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
];
const DIGESTS: NotificationDigest[] = ['immediate', 'hourly', 'daily'];
/** Between 60 and 86400 seconds (rules.go). The default of the server is 900. */
const COOLDOWNS = [60, 300, 900, 1800, 3600, 10800, 21600, 43200, 86400];
const DEFAULT_COOLDOWN = 900;

/** Config fields per kind, in the order of the form. The server ignores the others. */
const CONFIG_FIELDS: Record<NotificationChannelKind, (keyof NotificationChannelConfig)[]> = {
  email: ['address'],
  webhook: ['url', 'secret'],
  discord: ['url'],
  slack: ['url'],
  matrix: ['homeserver', 'room_id', 'access_token'],
};

function isKind(value: string): value is NotificationChannelKind {
  return (KINDS as string[]).includes(value);
}

/** Own notification channels and the rules that send to them. */
export function NotificationsView() {
  const t = useT();
  const channels = useFreshQuery(CHANNELS_KEY, (api, signal) =>
    api.public.me.notifications.channels.list({ signal }),
  );
  const rules = useFreshQuery(RULES_KEY, (api, signal) =>
    api.public.me.notifications.rules.list({ signal }),
  );
  const [channelForm, setChannelForm] = useState<NotificationChannel | 'new' | null>(null);
  const [ruleForm, setRuleForm] = useState<NotificationRule | 'new' | null>(null);
  const demo = channels.meta?.demo ?? rules.meta?.demo;
  const unverified = channels.data?.some((channel) => channel.verified_at === null) ?? false;
  const reloadAll = () => {
    void channels.reload();
    void rules.reload();
  };

  return (
    <>
      <PageHeader title={t('notify.title')} description={t('notify.description')} demo={demo} />
      {unverified ? <Banner tone="warn">{t('notify.verifyNote')}</Banner> : null}
      <div className={styles.columns}>
        <Section
          title={t('notify.channels.title')}
          description={t('notify.channels.description')}
          aside={
            <Button
              size="sm"
              variant="secondary"
              iconStart={<Plus aria-hidden="true" />}
              onPress={() => setChannelForm('new')}
              isDisabled={!channels.data}
            >
              {t('notify.channels.add')}
            </Button>
          }
        >
          {channels.data ? (
            <ChannelList
              channels={channels.data}
              rules={rules.data ?? []}
              demo={demo === true}
              onEdit={setChannelForm}
              onChange={reloadAll}
            />
          ) : channels.error ? (
            <ErrorState problem={channels.error.problem} onRetry={() => void channels.reload()} />
          ) : (
            <Skeleton height={160} />
          )}
        </Section>
        <Section
          title={t('notify.rules.title')}
          description={t('notify.rules.description')}
          aside={
            <Button
              size="sm"
              variant="secondary"
              iconStart={<Plus aria-hidden="true" />}
              onPress={() => setRuleForm('new')}
              isDisabled={!channels.data || channels.data.length === 0 || !rules.data}
            >
              {t('notify.rules.add')}
            </Button>
          }
        >
          {rules.data ? (
            <RuleList
              rules={rules.data}
              channels={channels.data ?? []}
              onEdit={setRuleForm}
              onChange={() => void rules.reload()}
            />
          ) : rules.error ? (
            <ErrorState problem={rules.error.problem} onRetry={() => void rules.reload()} />
          ) : (
            <Skeleton height={160} />
          )}
          {channels.data && channels.data.length === 0 ? (
            <p className={styles.quiet}>{t('notify.rules.needChannel')}</p>
          ) : null}
        </Section>
      </div>
      <Dialog
        title={
          channelForm === 'new' ? t('notify.channels.addTitle') : t('notify.channels.editTitle')
        }
        isOpen={channelForm !== null}
        onOpenChange={(open) => {
          if (!open) setChannelForm(null);
        }}
        isDismissable={false}
        size="md"
      >
        {(close) =>
          channelForm ? (
            <ChannelForm
              channel={channelForm === 'new' ? null : channelForm}
              onCancel={close}
              onSaved={() => {
                close();
                reloadAll();
              }}
            />
          ) : null
        }
      </Dialog>
      <Dialog
        title={ruleForm === 'new' ? t('notify.rules.addTitle') : t('notify.rules.editTitle')}
        isOpen={ruleForm !== null}
        onOpenChange={(open) => {
          if (!open) setRuleForm(null);
        }}
        isDismissable={false}
        size="lg"
      >
        {(close) =>
          ruleForm ? (
            <RuleForm
              rule={ruleForm === 'new' ? null : ruleForm}
              channels={channels.data ?? []}
              onCancel={close}
              onSaved={() => {
                close();
                void rules.reload();
              }}
            />
          ) : null
        }
      </Dialog>
    </>
  );
}

// ---------------------------------------------------------------------------
// Channels
// ---------------------------------------------------------------------------

function ChannelList({
  channels,
  rules,
  demo,
  onEdit,
  onChange,
}: {
  channels: NotificationChannel[];
  rules: NotificationRule[];
  demo: boolean;
  onEdit: (channel: NotificationChannel) => void;
  onChange: () => void;
}) {
  const t = useT();
  const api = useApiClient();
  const confirm = useConfirm();
  const remove = useMutation((api, id: string) => api.public.me.notifications.channels.remove(id));
  const [verifying, setVerifying] = useState<string | null>(null);
  const [codeFor, setCodeFor] = useState<NotificationChannel | null>(null);

  const verify = async (channel: NotificationChannel) => {
    setVerifying(channel.id);
    try {
      const { data } = await api.public.me.notifications.channels.verify(channel.id);
      if (!data.sent) {
        toast.error(
          data.method === 'code'
            ? t('notify.channels.codeFailed')
            : t('notify.channels.testFailed'),
          data.error || undefined,
        );
      } else if (data.method === 'code') {
        toast.ok(t('notify.channels.codeSent'));
        setCodeFor(channel);
      } else {
        toast.ok(t('notify.channels.testSent'));
      }
      onChange();
    } catch (cause) {
      toast.error(t('notify.channels.verifyFailed'), toApiError(cause).problem.detail);
    } finally {
      setVerifying(null);
    }
  };

  if (channels.length === 0) {
    return (
      <EmptyState
        title={t('notify.channels.emptyTitle')}
        description={t('notify.channels.emptyText')}
        compact
      />
    );
  }

  const drop = async (channel: NotificationChannel) => {
    const count = rules.filter((rule) => rule.channel_id === channel.id).length;
    const confirmed = await confirm({
      title: t('notify.channels.deleteConfirm', { name: channel.name }),
      description:
        count > 0
          ? t('notify.channels.deleteTextRules', { count })
          : t('notify.channels.deleteText'),
      confirmLabel: t('notify.channels.delete'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await remove.run(channel.id);
    if (!result) {
      toast.error(remove.error?.problem.detail ?? t('ui.error.generic'));
      return;
    }
    toast.ok(t('notify.channels.deleted'));
    onChange();
  };

  return (
    <>
      <ul className={styles.list} aria-label={t('notify.channels.label')}>
        {channels.map((channel) => (
          <li key={channel.id}>
            <div className={styles.listMain}>
              <span className={styles.flags}>
                <span>{channel.name}</span>
                <Tag size="sm">
                  {isKind(channel.kind) ? t(`notify.channels.kinds.${channel.kind}`) : channel.kind}
                </Tag>
                <Tag size="sm" tone={channel.enabled ? 'accent' : 'neutral'}>
                  {channel.enabled
                    ? t('notify.channels.enabledTag')
                    : t('notify.channels.disabledTag')}
                </Tag>
                <Tag size="sm" tone={channel.verified_at ? 'accent' : 'warn'}>
                  {channel.verified_at
                    ? t('notify.channels.verified')
                    : t('notify.channels.unverified')}
                </Tag>
              </span>
              <span className={styles.listDetail}>
                {channel.config_summary !== null ? (
                  <span className="np-mono">{channel.config_summary}</span>
                ) : (
                  t('notify.channels.noSummary')
                )}
              </span>
              <span className={styles.listDetail}>
                {channel.last_success_at ? (
                  <>
                    {t('notify.channels.lastSuccess')} <TimeAgo at={channel.last_success_at} />
                  </>
                ) : (
                  t('notify.channels.noSuccess')
                )}
              </span>
              {channel.last_error ? (
                <span className={styles.error}>
                  {t('notify.channels.lastError', { error: channel.last_error })}
                </span>
              ) : null}
            </div>
            <div className={styles.actions}>
              {channel.verified_at === null ? (
                <Button
                  size="sm"
                  variant="secondary"
                  onPress={() => void verify(channel)}
                  loading={verifying === channel.id}
                  isDisabled={verifying !== null}
                >
                  {t('notify.channels.verify')}
                </Button>
              ) : null}
              {channel.verified_at === null && channel.kind === 'email' ? (
                <Button size="sm" variant="ghost" onPress={() => setCodeFor(channel)}>
                  {t('notify.channels.enterCode')}
                </Button>
              ) : null}
              <Button size="sm" variant="ghost" onPress={() => onEdit(channel)}>
                {t('notify.channels.edit')}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                onPress={() => void drop(channel)}
                isDisabled={remove.isPending}
              >
                {t('notify.channels.delete')}
              </Button>
            </div>
          </li>
        ))}
      </ul>
      <Dialog
        title={t('notify.channels.codeTitle')}
        isOpen={codeFor !== null}
        onOpenChange={(open) => {
          if (!open) setCodeFor(null);
        }}
        isDismissable={false}
        size="sm"
      >
        {(close) =>
          codeFor ? (
            <CodeForm
              channel={codeFor}
              demo={demo}
              onCancel={close}
              onConfirmed={() => {
                close();
                onChange();
              }}
            />
          ) : null
        }
      </Dialog>
    </>
  );
}

/** The code an email channel received after "Confirm". */
function CodeForm({
  channel,
  demo,
  onCancel,
  onConfirmed,
}: {
  channel: NotificationChannel;
  demo: boolean;
  onCancel: () => void;
  onConfirmed: () => void;
}) {
  const t = useT();
  const [code, setCode] = useState('');
  const confirmCode = useMutation((api, value: string) =>
    api.public.me.notifications.channels.confirm(channel.id, { code: value }),
  );
  const error = confirmCode.error;
  const general = generalMessage(error, ['code'], t('ui.error.generic'));

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (confirmCode.isPending) return;
    const result = await confirmCode.run(code.trim());
    if (result) {
      toast.ok(t('notify.channels.confirmed', { name: channel.name }));
      onConfirmed();
    }
  };

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <p className={styles.hint}>
        {t('notify.channels.codeText', { summary: channel.config_summary ?? channel.name })}
      </p>
      {demo ? (
        <p className={styles.hint}>{t('notify.channels.codeDemo', { code: '12345678' })}</p>
      ) : null}
      <Input
        label={t('notify.channels.code')}
        value={code}
        onChange={setCode}
        maxLength={32}
        isRequired
        autoFocus
        autoComplete="one-time-code"
        mono
        errorMessage={error?.fieldErrors.code ? t('notify.channels.codeWrong') : undefined}
      />
      <div className={styles.dialogActions}>
        <Button variant="ghost" onPress={onCancel}>
          {t('notify.channels.cancel')}
        </Button>
        <Button
          type="submit"
          variant="primary"
          loading={confirmCode.isPending}
          isDisabled={code.trim() === ''}
        >
          {t('notify.channels.confirm')}
        </Button>
      </div>
    </form>
  );
}

const CONFIG_LABELS = {
  address: 'notify.channels.address',
  url: 'notify.channels.url',
  secret: 'notify.channels.secret',
  homeserver: 'notify.channels.homeserver',
  room_id: 'notify.channels.roomId',
  access_token: 'notify.channels.accessToken',
} as const;

function configHint(kind: NotificationChannelKind, field: keyof NotificationChannelConfig) {
  switch (field) {
    case 'url':
      return kind === 'discord'
        ? ('notify.channels.discordHint' as const)
        : kind === 'slack'
          ? ('notify.channels.slackHint' as const)
          : ('notify.channels.urlHint' as const);
    case 'secret':
      return 'notify.channels.secretHint' as const;
    case 'homeserver':
      return 'notify.channels.homeserverHint' as const;
    case 'room_id':
      return 'notify.channels.roomIdHint' as const;
    case 'access_token':
      return 'notify.channels.accessTokenHint' as const;
    default:
      return null;
  }
}

/** The general message of a failed request, when none of the fields of the form is named. */
function generalMessage(
  error: ApiError | undefined,
  fields: readonly string[],
  fallback: string,
): string | null {
  if (!error) return null;
  if (fields.some((field) => error.fieldErrors[field] !== undefined)) return null;
  return error.problem.detail ?? fallback;
}

function ChannelForm({
  channel,
  onCancel,
  onSaved,
}: {
  channel: NotificationChannel | null;
  onCancel: () => void;
  onSaved: () => void;
}) {
  const t = useT();
  const [name, setName] = useState(channel?.name ?? '');
  const [kind, setKind] = useState<NotificationChannelKind>(
    channel && isKind(channel.kind) ? channel.kind : 'email',
  );
  const [enabled, setEnabled] = useState(channel?.enabled ?? true);
  const [replace, setReplace] = useState(channel === null);
  const [config, setConfig] = useState<NotificationChannelConfig>({});
  const create = useMutation((api, body: NotificationChannelCreate) =>
    api.public.me.notifications.channels.create(body),
  );
  const update = useMutation((api, input: { id: string; body: NotificationChannelUpdate }) =>
    api.public.me.notifications.channels.update(input.id, input.body),
  );
  const error = channel ? update.error : create.error;
  const pending = create.isPending || update.isPending;
  const fields = CONFIG_FIELDS[kind];

  const cleanConfig = (): NotificationChannelConfig => {
    const out: NotificationChannelConfig = {};
    for (const field of fields) out[field] = (config[field] ?? '').trim();
    return out;
  };

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (pending) return;
    if (!channel) {
      const result = await create.run({ name: name.trim(), kind, config: cleanConfig(), enabled });
      if (result) {
        toast.ok(t('notify.channels.created'));
        onSaved();
      }
      return;
    }
    const body: NotificationChannelUpdate = {};
    if (name.trim() !== channel.name) body.name = name.trim();
    if (enabled !== channel.enabled) body.enabled = enabled;
    if (replace) body.config = cleanConfig();
    if (Object.keys(body).length === 0) {
      onCancel();
      return;
    }
    const result = await update.run({ id: channel.id, body });
    if (result) {
      toast.ok(t('notify.channels.saved'));
      onSaved();
    }
  };

  const formFields = ['name', 'kind', ...fields.map((field) => `config.${field}`)];
  const general = generalMessage(error, formFields, t('ui.error.generic'));

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      <Input
        label={t('notify.channels.name')}
        value={name}
        onChange={setName}
        maxLength={80}
        isRequired
        autoFocus
        errorMessage={fieldMessage(error, 'name')}
      />
      {channel ? (
        <p className={styles.quiet}>
          {t('notify.channels.kind')}:{' '}
          {isKind(channel.kind) ? t(`notify.channels.kinds.${channel.kind}`) : channel.kind}
        </p>
      ) : (
        <Select<NotificationChannelKind>
          label={t('notify.channels.kind')}
          selectedKey={kind}
          onSelectionChange={(value) => {
            setKind(value);
            setConfig({});
          }}
          errorMessage={fieldMessage(error, 'kind')}
          items={KINDS.map((id) => ({ id, label: t(`notify.channels.kinds.${id}`) }))}
        />
      )}
      {channel ? (
        <Checkbox isSelected={replace} onChange={setReplace}>
          {t('notify.channels.replace')}
        </Checkbox>
      ) : null}
      {channel && replace ? (
        <p className={styles.hint}>{t('notify.channels.replaceHint')}</p>
      ) : null}
      {replace
        ? fields.map((field) => {
            const secret = field === 'secret' || field === 'access_token';
            const hint = channel && secret ? 'notify.channels.keepSecret' : configHint(kind, field);
            return (
              <Input
                key={field}
                label={t(CONFIG_LABELS[field])}
                description={hint ? t(hint) : undefined}
                value={config[field] ?? ''}
                onChange={(value) => setConfig((current) => ({ ...current, [field]: value }))}
                type={field === 'address' ? 'email' : secret ? 'password' : 'text'}
                autoComplete={field === 'address' ? 'email' : 'off'}
                mono={field !== 'address'}
                isRequired={!secret || channel === null}
                maxLength={field === 'secret' ? 256 : 2000}
                errorMessage={fieldMessage(error, `config.${field}`)}
              />
            );
          })
        : null}
      <Switch isSelected={enabled} onChange={setEnabled}>
        {t('notify.channels.enabled')}
      </Switch>
      <div className={styles.dialogActions}>
        <Button variant="ghost" onPress={onCancel}>
          {t('notify.channels.cancel')}
        </Button>
        <Button type="submit" variant="primary" loading={pending} isDisabled={name.trim() === ''}>
          {channel ? t('notify.channels.save') : t('notify.channels.create')}
        </Button>
      </div>
    </form>
  );
}

// ---------------------------------------------------------------------------
// Rules
// ---------------------------------------------------------------------------

function cooldownLabel(t: ReturnType<typeof useT>, seconds: number): string {
  return seconds % 3600 === 0
    ? t('notify.rules.hours', { count: seconds / 3600 })
    : t('notify.rules.minutes', { count: Math.round(seconds / 60) });
}

function isSeverity(value: string | null): value is Severity {
  return value !== null && (SEVERITIES as string[]).includes(value);
}

function isCategory(value: string): value is IncidentCategory {
  return (CATEGORIES as string[]).includes(value);
}

function isDigest(value: string): value is NotificationDigest {
  return (DIGESTS as string[]).includes(value);
}

function RuleList({
  rules,
  channels,
  onEdit,
  onChange,
}: {
  rules: NotificationRule[];
  channels: NotificationChannel[];
  onEdit: (rule: NotificationRule) => void;
  onChange: () => void;
}) {
  const t = useT();
  const confirm = useConfirm();
  const remove = useMutation((api, id: string) => api.public.me.notifications.rules.remove(id));

  if (rules.length === 0) {
    return (
      <EmptyState
        title={t('notify.rules.emptyTitle')}
        description={t('notify.rules.emptyText')}
        compact
      />
    );
  }

  const drop = async (rule: NotificationRule) => {
    const confirmed = await confirm({
      title: t('notify.rules.deleteConfirm', { name: rule.name }),
      description: t('notify.rules.deleteText'),
      confirmLabel: t('notify.rules.delete'),
      tone: 'danger',
    });
    if (!confirmed) return;
    const result = await remove.run(rule.id);
    if (!result) {
      toast.error(remove.error?.problem.detail ?? t('ui.error.generic'));
      return;
    }
    toast.ok(t('notify.rules.deleted'));
    onChange();
  };

  const summary = (rule: NotificationRule): string => {
    const f = rule.filter;
    const parts: string[] = [];
    if (f.events.length === 1) {
      parts.push(
        f.events[0] === 'incident.resolved'
          ? t('notify.rules.filterResolved')
          : t('notify.rules.filterCreated'),
      );
    }
    if (isSeverity(f.min_severity)) {
      parts.push(
        t('notify.rules.filterSeverity', { severity: t(`state.severity.${f.min_severity}`) }),
      );
    }
    if (f.categories.length > 0)
      parts.push(t('notify.rules.filterCategories', { count: f.categories.length }));
    if (f.countries.length > 0)
      parts.push(t('notify.rules.filterCountries', { list: f.countries.join(', ') }));
    if (f.asns.length > 0)
      parts.push(
        t('notify.rules.filterAsns', { list: f.asns.map((asn) => `AS${asn}`).join(', ') }),
      );
    if (f.providers.length > 0)
      parts.push(t('notify.rules.filterProviders', { list: f.providers.join(', ') }));
    if (parts.length === 0) return t('notify.rules.filterAll');
    const text = parts.join(', ');
    return text.charAt(0).toLocaleUpperCase(t.locale) + text.slice(1);
  };

  return (
    <ul className={styles.list} aria-label={t('notify.rules.label')}>
      {rules.map((rule) => {
        const channel = channels.find((entry) => entry.id === rule.channel_id);
        return (
          <li key={rule.id}>
            <div className={styles.listMain}>
              <span className={styles.flags}>
                <span>{rule.name}</span>
                <Tag size="sm" tone={rule.enabled ? 'accent' : 'neutral'}>
                  {rule.enabled ? t('notify.rules.enabledTag') : t('notify.rules.disabledTag')}
                </Tag>
              </span>
              <span className={styles.listDetail}>{summary(rule)}</span>
              <span className={styles.listDetail}>
                {t('notify.rules.to', {
                  channel: channel?.name ?? t('notify.rules.unknownChannel'),
                })}
                . {isDigest(rule.digest) ? t(`notify.rules.digests.${rule.digest}`) : rule.digest}.{' '}
                {t('notify.rules.every', { interval: cooldownLabel(t, rule.cooldown_sec) })}
              </span>
            </div>
            <div className={styles.actions}>
              <Button size="sm" variant="ghost" onPress={() => onEdit(rule)}>
                {t('notify.rules.edit')}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                onPress={() => void drop(rule)}
                isDisabled={remove.isPending}
              >
                {t('notify.rules.delete')}
              </Button>
            </div>
          </li>
        );
      })}
    </ul>
  );
}

function splitList(text: string): string[] {
  return text
    .split(/[\s,;]+/)
    .map((entry) => entry.trim())
    .filter((entry) => entry !== '');
}

/** "AS3320", "as 3320" and "3320" are the same. Anything else goes to the server as 0 and is refused there. */
function parseAsns(text: string): number[] {
  return splitList(text.replace(/\bAS\s*/gi, '')).map((entry) => {
    const value = Number(entry);
    return Number.isInteger(value) ? value : 0;
  });
}

function toggle<T>(list: T[], value: T, on: boolean): T[] {
  return on
    ? list.includes(value)
      ? list
      : [...list, value]
    : list.filter((entry) => entry !== value);
}

function RuleForm({
  rule,
  channels,
  onCancel,
  onSaved,
}: {
  rule: NotificationRule | null;
  channels: NotificationChannel[];
  onCancel: () => void;
  onSaved: () => void;
}) {
  const t = useT();
  const filter = rule?.filter;
  const [name, setName] = useState(rule?.name ?? '');
  const [channelId, setChannelId] = useState(rule?.channel_id ?? channels[0]?.id ?? '');
  const [events, setEvents] = useState<NotificationRuleEvent[]>(
    (filter?.events ?? []).filter((event): event is NotificationRuleEvent =>
      (EVENTS as string[]).includes(event),
    ),
  );
  const [severity, setSeverity] = useState<Severity | 'any'>(
    isSeverity(filter?.min_severity ?? null) ? (filter?.min_severity as Severity) : 'any',
  );
  const [categories, setCategories] = useState<IncidentCategory[]>(
    (filter?.categories ?? []).filter(isCategory),
  );
  const [countries, setCountries] = useState((filter?.countries ?? []).join(', '));
  const [asns, setAsns] = useState((filter?.asns ?? []).join(', '));
  const [providers, setProviders] = useState((filter?.providers ?? []).join(', '));
  const [digest, setDigest] = useState<NotificationDigest>(
    rule && isDigest(rule.digest) ? rule.digest : 'immediate',
  );
  const [cooldown, setCooldown] = useState(String(rule?.cooldown_sec ?? DEFAULT_COOLDOWN));
  const [enabled, setEnabled] = useState(rule?.enabled ?? true);
  const save = useMutation((api, body: NotificationRuleCreate) =>
    rule
      ? api.public.me.notifications.rules.update(rule.id, body)
      : api.public.me.notifications.rules.create(body),
  );

  const cooldownValues = COOLDOWNS.includes(Number(cooldown))
    ? COOLDOWNS
    : [...COOLDOWNS, Number(cooldown)].sort((a, b) => a - b);

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (save.isPending) return;
    const result = await save.run({
      channel_id: channelId,
      name: name.trim(),
      enabled,
      filter: {
        events,
        min_severity: severity === 'any' ? null : severity,
        categories,
        countries: splitList(countries).map((code) => code.toUpperCase()),
        asns: parseAsns(asns),
        providers: splitList(providers).map((slug) => slug.toLowerCase()),
      },
      cooldown_sec: Number(cooldown),
      digest,
    });
    if (result) {
      toast.ok(rule ? t('notify.rules.saved') : t('notify.rules.created'));
      onSaved();
    }
  };

  const error = save.error;
  const formFields = [
    'name',
    'channel_id',
    'filter',
    'filter.events',
    'filter.min_severity',
    'filter.categories',
    'filter.countries',
    'filter.asns',
    'filter.providers',
    'cooldown_sec',
    'digest',
  ];
  const general = generalMessage(error, formFields, t('ui.error.generic'));
  const filterError = fieldMessage(error, 'filter');
  const eventsError = fieldMessage(error, 'filter.events');
  const categoriesError = fieldMessage(error, 'filter.categories');

  return (
    <form className={styles.form} onSubmit={(event) => void submit(event)} noValidate>
      {general ? <Banner tone="crit">{general}</Banner> : null}
      {filterError ? <Banner tone="crit">{filterError}</Banner> : null}
      <div className={styles.formGrid}>
        <Input
          label={t('notify.rules.name')}
          value={name}
          onChange={setName}
          maxLength={80}
          isRequired
          autoFocus
          errorMessage={fieldMessage(error, 'name')}
        />
        <Select
          label={t('notify.rules.channel')}
          selectedKey={channelId}
          onSelectionChange={setChannelId}
          isRequired
          fullWidth
          errorMessage={fieldMessage(error, 'channel_id')}
          items={channels.map((channel) => ({
            id: channel.id,
            label: channel.name,
            description: isKind(channel.kind)
              ? t(`notify.channels.kinds.${channel.kind}`)
              : channel.kind,
          }))}
        />
      </div>
      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('notify.rules.events')}</legend>
        <Checkbox
          isSelected={events.includes('incident.created')}
          onChange={(on) => setEvents((current) => toggle(current, 'incident.created', on))}
        >
          {t('notify.rules.eventCreated')}
        </Checkbox>
        <Checkbox
          isSelected={events.includes('incident.resolved')}
          onChange={(on) => setEvents((current) => toggle(current, 'incident.resolved', on))}
        >
          {t('notify.rules.eventResolved')}
        </Checkbox>
        <span className={styles.hint}>{t('notify.rules.eventsHint')}</span>
        {eventsError ? <span className={styles.error}>{eventsError}</span> : null}
      </fieldset>
      <Select<Severity | 'any'>
        label={t('notify.rules.severity')}
        selectedKey={severity}
        onSelectionChange={setSeverity}
        errorMessage={fieldMessage(error, 'filter.min_severity')}
        items={[
          { id: 'any' as const, label: t('notify.rules.anySeverity') },
          ...SEVERITIES.map((id) => ({ id, label: t(`state.severity.${id}`) })),
        ]}
      />
      <fieldset className={styles.fieldset}>
        <legend className={styles.legend}>{t('notify.rules.categories')}</legend>
        <div className={styles.checkGrid}>
          {CATEGORIES.map((category) => (
            <Checkbox
              key={category}
              size="sm"
              isSelected={categories.includes(category)}
              onChange={(on) => setCategories((current) => toggle(current, category, on))}
            >
              {t(`state.category.${category}`)}
            </Checkbox>
          ))}
        </div>
        <span className={styles.hint}>{t('notify.rules.categoriesHint')}</span>
        {categoriesError ? <span className={styles.error}>{categoriesError}</span> : null}
      </fieldset>
      <div className={styles.formGrid}>
        <Input
          label={t('notify.rules.countries')}
          description={t('notify.rules.countriesHint')}
          value={countries}
          onChange={setCountries}
          mono
          errorMessage={fieldMessage(error, 'filter.countries')}
        />
        <Input
          label={t('notify.rules.asns')}
          description={t('notify.rules.asnsHint')}
          value={asns}
          onChange={setAsns}
          mono
          errorMessage={fieldMessage(error, 'filter.asns')}
        />
      </div>
      <Input
        label={t('notify.rules.providers')}
        description={t('notify.rules.providersHint')}
        value={providers}
        onChange={setProviders}
        mono
        errorMessage={fieldMessage(error, 'filter.providers')}
      />
      <div className={styles.formGrid}>
        <Select<NotificationDigest>
          label={t('notify.rules.digest')}
          selectedKey={digest}
          onSelectionChange={setDigest}
          fullWidth
          errorMessage={fieldMessage(error, 'digest')}
          items={DIGESTS.map((id) => ({ id, label: t(`notify.rules.digests.${id}`) }))}
        />
        <Select
          label={t('notify.rules.cooldown')}
          description={t('notify.rules.cooldownHint')}
          selectedKey={cooldown}
          onSelectionChange={setCooldown}
          fullWidth
          errorMessage={fieldMessage(error, 'cooldown_sec')}
          items={cooldownValues.map((seconds) => ({
            id: String(seconds),
            label: cooldownLabel(t, seconds),
          }))}
        />
      </div>
      <Switch isSelected={enabled} onChange={setEnabled}>
        {t('notify.rules.enabled')}
      </Switch>
      <div className={styles.dialogActions}>
        <Button variant="ghost" onPress={onCancel}>
          {t('notify.rules.cancel')}
        </Button>
        <Button
          type="submit"
          variant="primary"
          loading={save.isPending}
          isDisabled={name.trim() === '' || channelId === ''}
        >
          {rule ? t('notify.rules.save') : t('notify.rules.create')}
        </Button>
      </div>
    </form>
  );
}

/**
 * Demo handlers of the own account on the public API: API keys (/me/api-keys), notification
 * channels and rules (/me/notifications/*), and reports (POST /reports).
 *
 * The rules follow backend/internal/publicapi/account (apikeys.go, channels.go, rules.go,
 * reports.go) and backend/internal/auth (apikeys.go, channelconfig.go): the same limits, field
 * names and messages. The data is synthetic: example.org addresses and made-up names. Changes
 * live in the memory of the world for as long as the demo runs.
 */

import { ApiError } from '../errors';
import type { CreatedAPIKey, ChannelConfig, VerifyChannelResult } from '../types-public';
import type {
  ApiKey,
  NotificationChannel,
  NotificationRule,
  NotificationRuleFilter,
  ReportReceipt,
} from '../types-additions';
import {
  bodyObject,
  conflict,
  notFound,
  param,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import type { World } from './model';
import { DAY, HOUR, iso, rngFor, type Rng } from './rng';

const PUBLIC = '/api/v1';

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const BASE32 = 'abcdefghijklmnopqrstuvwxyz234567';

// auth/apikeys.go
const KEY_SCOPES = ['read', 'explore'];
const MAX_KEYS = 10;
const DEFAULT_KEY_RATE = 120;

// publicapi/account
const MAX_CHANNELS = 10;
const MAX_RULES = 50;
const CHANNEL_KINDS = ['email', 'webhook', 'discord', 'slack', 'matrix'];
const RULE_EVENTS = ['incident.created', 'incident.resolved'];
const RULE_DIGESTS = ['immediate', 'hourly', 'daily'];
const RULE_SEVERITIES = ['informational', 'minor', 'moderate', 'major', 'critical'];
const RULE_CATEGORIES = [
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
const MIN_COOLDOWN = 60;
const MAX_COOLDOWN = 86400;
const DEFAULT_COOLDOWN = 900;
const PROVIDER_SLUG = /^[a-z0-9][a-z0-9._-]{0,62}$/;

// publicapi/account/reports.go
export const REPORT_KINDS = ['opt_out', 'abuse', 'data_removal', 'other'];
export const REPORTS_PER_HOUR = 5;
const MAX_CONTACT = 200;
const MAX_SUBJECT = 300;
const MAX_MESSAGE = 5000;

interface StoredChannel extends NotificationChannel {
  config: ChannelConfig;
}

interface StoredReport {
  id: string;
  kind: string;
  contact: string;
  subject: string;
  message: string;
  at: number;
}

interface MeState {
  userId: string;
  keys: ApiKey[];
  channels: StoredChannel[];
  rules: NotificationRule[];
  reports: StoredReport[];
  counter: number;
}

const states = new WeakMap<World, MeState>();

type Field = { field: string; message: string };

function randomBase32(rng: Rng, length: number): string {
  let out = '';
  for (let i = 0; i < length; i += 1) out += BASE32[rng.int(0, BASE32.length - 1)];
  return out;
}

function emptyFilter(): NotificationRuleFilter {
  return { events: [], min_severity: null, categories: [], countries: [], asns: [], providers: [] };
}

function build(world: World): MeState {
  const userId = world.community.me.user_id;
  const rng = rngFor(world.seed, 'me-account');
  const day = world.dayStart;
  const keys: ApiKey[] = [
    {
      id: rng.uuid(),
      user_id: userId,
      name: 'Demo dashboard script',
      prefix: randomBase32(rng, 8),
      scopes: ['read'],
      rate_limit_per_min: DEFAULT_KEY_RATE,
      last_used_at: iso(day - 3 * HOUR),
      expires_at: null,
      revoked_at: null,
      created_at: iso(day - 40 * DAY),
    },
    {
      id: rng.uuid(),
      user_id: userId,
      name: 'Demo notebook',
      prefix: randomBase32(rng, 8),
      scopes: ['read', 'explore'],
      rate_limit_per_min: DEFAULT_KEY_RATE,
      last_used_at: iso(day - 9 * DAY),
      expires_at: null,
      revoked_at: iso(day - 8 * DAY),
      created_at: iso(day - 90 * DAY),
    },
  ];
  const mail: StoredChannel = {
    id: rng.uuid(),
    name: 'Demo mailbox',
    kind: 'email',
    config: { address: 'contributor@example.org' },
    config_summary: 'contributor@example.org',
    enabled: true,
    verified_at: iso(day - 30 * DAY),
    last_success_at: iso(day - 2 * DAY),
    last_error: '',
    created_at: iso(day - 30 * DAY),
    updated_at: iso(day - 2 * DAY),
  };
  const hook: StoredChannel = {
    id: rng.uuid(),
    name: 'Demo webhook',
    kind: 'webhook',
    config: { url: 'https://hooks.example.org/demo/netpulse', secret: 'demo-signing-secret-0001' },
    config_summary: 'hooks.example.org',
    enabled: true,
    verified_at: null,
    last_success_at: null,
    last_error: '',
    created_at: iso(day - 5 * DAY),
    updated_at: iso(day - 5 * DAY),
  };
  const rules: NotificationRule[] = [
    {
      id: rng.uuid(),
      channel_id: mail.id,
      name: 'Major incidents in my countries',
      enabled: true,
      filter: {
        ...emptyFilter(),
        events: ['incident.created'],
        min_severity: 'major',
        countries: ['DE', 'NL'],
      },
      cooldown_sec: DEFAULT_COOLDOWN,
      digest: 'immediate',
      created_at: iso(day - 30 * DAY),
      updated_at: iso(day - 30 * DAY),
    },
    {
      id: rng.uuid(),
      channel_id: hook.id,
      name: 'DNS resolver outages',
      enabled: false,
      filter: { ...emptyFilter(), categories: ['dns_resolver_outage'] },
      cooldown_sec: 3600,
      digest: 'hourly',
      created_at: iso(day - 5 * DAY),
      updated_at: iso(day - 5 * DAY),
    },
  ];
  return { userId, keys, channels: [mail, hook], rules, reports: [], counter: 0 };
}

function stateOf(world: World): MeState {
  let current = states.get(world);
  if (!current) {
    current = build(world);
    states.set(world, current);
  }
  return current;
}

function nextRng(ctx: Ctx, s: MeState, what: string): Rng {
  s.counter += 1;
  return rngFor(ctx.world.seed, `me-${what}`, 1000 + s.counter);
}

function hasControl(text: string): boolean {
  return [...text].some((char) => {
    const code = char.charCodeAt(0);
    return code < 0x20 || (code >= 0x7f && code < 0xa0);
  });
}

/** cleanName of account.go. */
function cleanName(field: string, value: unknown): { value: string; problem?: Field } {
  const text = typeof value === 'string' ? value.trim() : '';
  if (text === '' || [...text].length > 80 || hasControl(text)) {
    return { value: '', problem: { field, message: 'must have 1 to 80 characters on one line' } };
  }
  return { value: text };
}

function has(body: Record<string, unknown>, field: string): boolean {
  return body[field] !== undefined && body[field] !== null;
}

function stringList(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((entry): entry is string => typeof entry === 'string')
    : [];
}

// ---------------------------------------------------------------------------
// API keys
// ---------------------------------------------------------------------------

function listKeys(ctx: Ctx): Reply<ApiKey[]> {
  const s = stateOf(ctx.world);
  return { data: [...s.keys].sort((a, b) => (a.created_at < b.created_at ? 1 : -1)) };
}

function mint(
  ctx: Ctx,
  s: MeState,
  input: { name: string; scopes: string[]; expires: string | null },
): CreatedAPIKey {
  const active = s.keys.filter(
    (key) =>
      key.revoked_at === null && (key.expires_at === null || Date.parse(key.expires_at) > ctx.now),
  ).length;
  if (active >= MAX_KEYS)
    throw conflict(`An account can have at most ${MAX_KEYS} active API keys. Revoke one first.`);
  const rng = nextRng(ctx, s, 'key');
  const prefix = randomBase32(rng, 8);
  const key: ApiKey = {
    id: rng.uuid(),
    user_id: s.userId,
    name: input.name,
    prefix,
    scopes: input.scopes,
    rate_limit_per_min: DEFAULT_KEY_RATE,
    last_used_at: null,
    expires_at: input.expires,
    revoked_at: null,
    created_at: iso(ctx.now),
  };
  s.keys.unshift(key);
  return { ...key, key: `np_${prefix}_${randomBase32(rng, 32)}` };
}

function createKey(ctx: Ctx): Reply<CreatedAPIKey> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  if (has(body, 'rate_limit_per_min')) {
    throw validation(
      [
        {
          field: 'rate_limit_per_min',
          message: 'cannot be set; ask the operators for a higher limit',
        },
      ],
      'The rate limit of a key cannot be chosen here.',
    );
  }
  const name = typeof body.name === 'string' ? body.name.trim() : '';
  if (name === '' || name.length > 80) {
    throw validation(
      [{ field: 'name', message: 'must have 1 to 80 characters' }],
      'The key needs a name.',
    );
  }
  let scopes = [...new Set(stringList(body.scopes))];
  if (scopes.length === 0) scopes = ['read'];
  if (scopes.some((scope) => !KEY_SCOPES.includes(scope))) {
    throw validation(
      [{ field: 'scopes', message: `must be a subset of: ${KEY_SCOPES.join(', ')}` }],
      'Unknown scope.',
    );
  }
  let expires: string | null = null;
  if (typeof body.expires_at === 'string' && body.expires_at !== '') {
    const at = Date.parse(body.expires_at);
    if (!Number.isFinite(at))
      throw validation([{ field: 'expires_at', message: 'must be an RFC 3339 timestamp' }]);
    if (at <= ctx.now) {
      throw validation(
        [{ field: 'expires_at', message: 'must be in the future' }],
        'The expiry lies in the past.',
      );
    }
    expires = iso(at);
  }
  return { data: mint(ctx, s, { name, scopes, expires }) };
}

/** RevokeAPIKey only finds keys that are not revoked yet. */
function findActiveKey(s: MeState, id: string): ApiKey {
  const key = UUID.test(id)
    ? s.keys.find((entry) => entry.id === id && entry.revoked_at === null)
    : undefined;
  if (!key) throw notFound('API key not found.');
  return key;
}

function revokeKey(ctx: Ctx): Reply<undefined> {
  const key = findActiveKey(stateOf(ctx.world), param(ctx, 'id'));
  key.revoked_at = iso(ctx.now);
  return { data: undefined };
}

function rotateKey(ctx: Ctx): Reply<CreatedAPIKey> {
  const s = stateOf(ctx.world);
  const old = findActiveKey(s, param(ctx, 'id'));
  if (old.expires_at !== null && Date.parse(old.expires_at) <= ctx.now) {
    throw conflict('The key has expired. Create a new key instead of rotating it.');
  }
  old.revoked_at = iso(ctx.now);
  try {
    return { data: mint(ctx, s, { name: old.name, scopes: old.scopes, expires: old.expires_at }) };
  } catch (error) {
    old.revoked_at = null;
    throw error;
  }
}

// ---------------------------------------------------------------------------
// Notification channels
// ---------------------------------------------------------------------------

function httpsUrl(field: string, value: unknown, fields: Field[]): string {
  const raw = typeof value === 'string' ? value.trim() : '';
  try {
    const url = new URL(raw);
    if (url.protocol !== 'https:' || url.hostname === '') throw new Error('not https');
    if (url.username !== '' || url.password !== '') {
      fields.push({ field, message: 'Must not contain credentials.' });
      return '';
    }
    if (raw.length > 2000) {
      fields.push({ field, message: 'Must be at most 2000 characters.' });
      return '';
    }
    const host = url.hostname.toLowerCase();
    if (host === 'localhost' || /\.(localhost|internal|local)$/.test(host)) {
      fields.push({ field, message: 'Must be a public host.' });
      return '';
    }
    return url.toString();
  } catch {
    fields.push({ field, message: 'Must be an https URL.' });
    return '';
  }
}

/** ValidateChannelConfig of backend/internal/auth: the config fields of the kind, problems as config.<field>. */
function channelConfig(
  kind: string,
  value: unknown,
  keep?: ChannelConfig,
): { config: ChannelConfig; fields: Field[] } {
  const raw = typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : {};
  const fields: Field[] = [];
  const config: ChannelConfig = {};
  if (kind === 'email') {
    const address = typeof raw.address === 'string' ? raw.address.trim() : '';
    if (!EMAIL.test(address) || address.length > 254)
      fields.push({ field: 'config.address', message: 'Must be an email address.' });
    else config.address = address.toLowerCase();
  } else if (kind === 'matrix') {
    config.homeserver = httpsUrl('config.homeserver', raw.homeserver, fields);
    config.room_id = typeof raw.room_id === 'string' ? raw.room_id.trim() : '';
    if (
      !config.room_id.startsWith('!') ||
      !config.room_id.includes(':') ||
      config.room_id.length > 255
    ) {
      fields.push({
        field: 'config.room_id',
        message: 'Must be a room ID of the form !id:server.',
      });
    }
    config.access_token = typeof raw.access_token === 'string' ? raw.access_token.trim() : '';
    if (config.access_token === '') config.access_token = keep?.access_token ?? '';
    if (
      config.access_token === '' ||
      config.access_token.length > 2000 ||
      /[\r\n ]/.test(config.access_token)
    ) {
      fields.push({ field: 'config.access_token', message: 'Is required.' });
    }
  } else {
    config.url = httpsUrl('config.url', raw.url, fields);
    if (kind === 'webhook') {
      // auth.KeepChannelSecrets: an empty secret in a change keeps the stored one.
      const given = typeof raw.secret === 'string' ? raw.secret : '';
      const secret = given === '' ? (keep?.secret ?? '') : given;
      if (secret.length < 16 || secret.length > 256 || /[\r\n]/.test(secret)) {
        fields.push({
          field: 'config.secret',
          message: 'Must have 16 to 256 characters on one line.',
        });
      }
      config.secret = secret;
    }
  }
  return { config, fields };
}

/** ChannelConfig.Summary: never a secret. A webhook URL is a secret as a whole, only its host is shown. */
function summary(kind: string, config: ChannelConfig): string {
  if (kind === 'email') return config.address ?? '';
  if (kind === 'matrix') {
    try {
      return `${config.room_id ?? ''} on ${new URL(config.homeserver ?? '').host}`;
    } catch {
      return config.room_id ?? '';
    }
  }
  try {
    return new URL(config.url ?? '').host;
  } catch {
    return '';
  }
}

function publicChannel(channel: StoredChannel): NotificationChannel {
  const { config: _config, ...rest } = channel;
  return rest;
}

function findChannel(s: MeState, id: string): StoredChannel {
  const channel = UUID.test(id) ? s.channels.find((entry) => entry.id === id) : undefined;
  if (!channel) throw notFound('Notification channel not found.');
  return channel;
}

function listChannels(ctx: Ctx): Reply<NotificationChannel[]> {
  return { data: stateOf(ctx.world).channels.map(publicChannel) };
}

function createChannel(ctx: Ctx): Reply<NotificationChannel> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const name = cleanName('name', body.name);
  const kind = typeof body.kind === 'string' ? body.kind : '';
  if (!CHANNEL_KINDS.includes(kind)) {
    throw validation(
      [{ field: 'kind', message: `Must be one of ${CHANNEL_KINDS.join(', ')}.` }],
      'Unknown channel kind.',
    );
  }
  const { config, fields } = channelConfig(kind, body.config);
  const problems = [...(name.problem ? [name.problem] : []), ...fields];
  if (problems.length > 0) throw validation(problems, 'The channel is not valid.');
  if (s.channels.length >= MAX_CHANNELS) {
    throw conflict(
      `An account can have at most ${MAX_CHANNELS} notification channels. Delete one first.`,
    );
  }
  const at = iso(ctx.now);
  const channel: StoredChannel = {
    id: nextRng(ctx, s, 'channel').uuid(),
    name: name.value,
    kind,
    config,
    config_summary: summary(kind, config),
    enabled: body.enabled !== false,
    verified_at: null,
    last_success_at: null,
    last_error: '',
    created_at: at,
    updated_at: at,
  };
  s.channels.push(channel);
  return { data: publicChannel(channel) };
}

function updateChannel(ctx: Ctx): Reply<NotificationChannel> {
  const s = stateOf(ctx.world);
  const channel = findChannel(s, param(ctx, 'id'));
  const body = bodyObject(ctx);
  if (!has(body, 'name') && !has(body, 'enabled') && !has(body, 'config')) {
    throw validation([], 'The request changes nothing. Send name, enabled or config.');
  }
  const problems: Field[] = [];
  const name = has(body, 'name') ? cleanName('name', body.name) : null;
  if (name?.problem) problems.push(name.problem);
  if (has(body, 'kind') && body.kind !== channel.kind) {
    problems.push({ field: 'kind', message: 'cannot be changed; create a new channel instead' });
  }
  const next = has(body, 'config')
    ? channelConfig(channel.kind, body.config, channel.config)
    : null;
  if (next) problems.push(...next.fields);
  if (problems.length > 0) throw validation(problems, 'The channel is not valid.');
  if (name) channel.name = name.value;
  if (typeof body.enabled === 'boolean') channel.enabled = body.enabled;
  if (next) {
    // A new config is a new destination: it has to be verified again.
    channel.config = next.config;
    channel.config_summary = summary(channel.kind, next.config);
    channel.verified_at = null;
    channel.last_error = '';
  }
  channel.updated_at = iso(ctx.now);
  return { data: publicChannel(channel) };
}

/** The code the demo "mails" for an email channel. The page says it is a demo. */
export const DEMO_CHANNEL_CODE = '12345678';

/**
 * account.verifyChannel: the demo sends nothing. A test message counts as accepted, an email
 * channel waits for DEMO_CHANNEL_CODE.
 */
function verifyChannel(ctx: Ctx): Reply<VerifyChannelResult> {
  const s = stateOf(ctx.world);
  const channel = findChannel(s, param(ctx, 'id'));
  const at = iso(ctx.now);
  if (channel.kind === 'email') {
    return { data: { method: 'code', sent: true, error: '', channel: publicChannel(channel) } };
  }
  channel.verified_at ??= at;
  channel.last_success_at = at;
  channel.last_error = '';
  return { data: { method: 'test', sent: true, error: '', channel: publicChannel(channel) } };
}

function confirmChannel(ctx: Ctx): Reply<NotificationChannel> {
  const s = stateOf(ctx.world);
  const channel = findChannel(s, param(ctx, 'id'));
  const body = bodyObject(ctx);
  const code = typeof body.code === 'string' ? body.code.trim() : '';
  if (code === '' || code.length > 32) {
    throw validation(
      [{ field: 'code', message: 'Enter the code from the mail.' }],
      'The code is not valid.',
    );
  }
  if (code !== DEMO_CHANNEL_CODE) {
    throw validation(
      [{ field: 'code', message: 'The code is wrong or expired. Request a new one.' }],
      'The code is wrong or expired.',
    );
  }
  channel.verified_at ??= iso(ctx.now);
  return { data: publicChannel(channel) };
}

function deleteChannel(ctx: Ctx): Reply<undefined> {
  const s = stateOf(ctx.world);
  const channel = findChannel(s, param(ctx, 'id'));
  s.channels = s.channels.filter((entry) => entry !== channel);
  s.rules = s.rules.filter((rule) => rule.channel_id !== channel.id);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Notification rules
// ---------------------------------------------------------------------------

const FOREIGN_CHANNEL: Field = {
  field: 'channel_id',
  message: 'is not one of your notification channels',
};

function subset(field: string, values: string[], allowed: string[], problems: Field[]): string[] {
  const out = [...new Set(values)];
  if (out.some((value) => !allowed.includes(value))) {
    problems.push({ field, message: `must be a subset of: ${allowed.join(', ')}` });
    return [];
  }
  return out;
}

/** parseFilter of rules.go. Unknown keys are refused. */
function parseFilter(value: unknown, problems: Field[]): NotificationRuleFilter {
  const filter = emptyFilter();
  if (value === undefined || value === null) return filter;
  if (typeof value !== 'object' || Array.isArray(value)) {
    problems.push({
      field: 'filter',
      message:
        'must be an object with the keys events, min_severity, categories, countries, asns, providers',
    });
    return filter;
  }
  const raw = value as Record<string, unknown>;
  const known = ['events', 'min_severity', 'categories', 'countries', 'asns', 'providers'];
  const unknown = Object.keys(raw).find((key) => !known.includes(key));
  if (unknown) {
    problems.push({
      field: 'filter',
      message: `unknown key "${unknown}"; allowed: ${known.join(', ')}`,
    });
    return filter;
  }
  filter.events = subset('filter.events', stringList(raw.events), RULE_EVENTS, problems);
  filter.categories = subset(
    'filter.categories',
    stringList(raw.categories),
    RULE_CATEGORIES,
    problems,
  );
  const severity =
    typeof raw.min_severity === 'string' && raw.min_severity !== '' ? raw.min_severity : null;
  if (severity !== null && !RULE_SEVERITIES.includes(severity)) {
    problems.push({
      field: 'filter.min_severity',
      message: `must be one of: ${RULE_SEVERITIES.join(', ')}`,
    });
  }
  filter.min_severity = severity;
  const countries = stringList(raw.countries).map((code) => code.trim().toUpperCase());
  if (countries.some((code) => !/^[A-Z]{2}$/.test(code))) {
    problems.push({ field: 'filter.countries', message: 'must be ISO 3166-1 alpha-2 codes' });
  }
  filter.countries = [...new Set(countries)];
  if (filter.countries.length > 250)
    problems.push({ field: 'filter.countries', message: 'at most 250 entries' });
  const asns = Array.isArray(raw.asns) ? raw.asns : [];
  if (
    asns.some(
      (asn) => typeof asn !== 'number' || !Number.isInteger(asn) || asn < 1 || asn > 4294967295,
    )
  ) {
    problems.push({ field: 'filter.asns', message: 'must be AS numbers between 1 and 4294967295' });
  }
  filter.asns = [...new Set(asns.filter((asn): asn is number => typeof asn === 'number'))];
  if (filter.asns.length > 100)
    problems.push({ field: 'filter.asns', message: 'at most 100 entries' });
  const providers = stringList(raw.providers).map((slug) => slug.trim().toLowerCase());
  if (providers.some((slug) => !PROVIDER_SLUG.test(slug))) {
    problems.push({ field: 'filter.providers', message: 'must be provider slugs' });
  }
  filter.providers = [...new Set(providers)];
  if (filter.providers.length > 100)
    problems.push({ field: 'filter.providers', message: 'at most 100 entries' });
  return filter;
}

function checkCooldown(value: unknown, problems: Field[]): number {
  const n = typeof value === 'number' ? value : Number.NaN;
  if (!Number.isInteger(n) || n < MIN_COOLDOWN || n > MAX_COOLDOWN) {
    problems.push({
      field: 'cooldown_sec',
      message: `must be between ${MIN_COOLDOWN} and ${MAX_COOLDOWN}`,
    });
  }
  return n;
}

function checkDigest(value: unknown, problems: Field[]): string {
  const digest = typeof value === 'string' ? value : '';
  if (!RULE_DIGESTS.includes(digest))
    problems.push({ field: 'digest', message: `must be one of: ${RULE_DIGESTS.join(', ')}` });
  return digest;
}

function ownChannel(s: MeState, id: unknown): boolean {
  return typeof id === 'string' && s.channels.some((channel) => channel.id === id);
}

function listRules(ctx: Ctx): Reply<NotificationRule[]> {
  return { data: stateOf(ctx.world).rules };
}

function createRule(ctx: Ctx): Reply<NotificationRule> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const problems: Field[] = [];
  const name = cleanName('name', body.name);
  if (name.problem) problems.push(name.problem);
  if (typeof body.channel_id !== 'string' || !UUID.test(body.channel_id))
    problems.push(FOREIGN_CHANNEL);
  const filter = parseFilter(body.filter, problems);
  const cooldown = has(body, 'cooldown_sec')
    ? checkCooldown(body.cooldown_sec, problems)
    : DEFAULT_COOLDOWN;
  const digest = has(body, 'digest') ? checkDigest(body.digest, problems) : 'immediate';
  if (problems.length > 0) throw validation(problems, 'The rule is not valid.');
  if (s.rules.length >= MAX_RULES) {
    throw conflict(
      `An account can have at most ${MAX_RULES} notification rules. Delete one first.`,
    );
  }
  if (!ownChannel(s, body.channel_id)) {
    throw validation([FOREIGN_CHANNEL], 'The rule needs one of your own notification channels.');
  }
  const at = iso(ctx.now);
  const rule: NotificationRule = {
    id: nextRng(ctx, s, 'rule').uuid(),
    channel_id: body.channel_id as string,
    name: name.value,
    enabled: body.enabled !== false,
    filter,
    cooldown_sec: cooldown,
    digest,
    created_at: at,
    updated_at: at,
  };
  s.rules.push(rule);
  return { data: rule };
}

function findRule(s: MeState, id: string): NotificationRule {
  const rule = UUID.test(id) ? s.rules.find((entry) => entry.id === id) : undefined;
  if (!rule) throw notFound('Notification rule not found.');
  return rule;
}

function updateRule(ctx: Ctx): Reply<NotificationRule> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const fields = ['channel_id', 'name', 'enabled', 'filter', 'cooldown_sec', 'digest'];
  if (!fields.some((field) => has(body, field))) {
    throw validation(
      [],
      'The request changes nothing. Send channel_id, name, enabled, filter, cooldown_sec or digest.',
    );
  }
  const problems: Field[] = [];
  const name = has(body, 'name') ? cleanName('name', body.name) : null;
  if (name?.problem) problems.push(name.problem);
  if (
    has(body, 'channel_id') &&
    (typeof body.channel_id !== 'string' || !UUID.test(body.channel_id))
  ) {
    problems.push(FOREIGN_CHANNEL);
  }
  const filter = has(body, 'filter') ? parseFilter(body.filter, problems) : null;
  const cooldown = has(body, 'cooldown_sec') ? checkCooldown(body.cooldown_sec, problems) : null;
  const digest = has(body, 'digest') ? checkDigest(body.digest, problems) : null;
  if (problems.length > 0) throw validation(problems, 'The rule is not valid.');
  const rule = findRule(s, param(ctx, 'id'));
  if (has(body, 'channel_id') && !ownChannel(s, body.channel_id)) {
    throw validation([FOREIGN_CHANNEL], 'The rule needs one of your own notification channels.');
  }
  if (has(body, 'channel_id')) rule.channel_id = body.channel_id as string;
  if (name) rule.name = name.value;
  if (typeof body.enabled === 'boolean') rule.enabled = body.enabled;
  if (filter) rule.filter = filter;
  if (cooldown !== null) rule.cooldown_sec = cooldown;
  if (digest !== null) rule.digest = digest;
  rule.updated_at = iso(ctx.now);
  return { data: rule };
}

function deleteRule(ctx: Ctx): Reply<undefined> {
  const s = stateOf(ctx.world);
  const rule = findRule(s, param(ctx, 'id'));
  s.rules = s.rules.filter((entry) => entry !== rule);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Reports
// ---------------------------------------------------------------------------

function rateLimited(retryAfterSec: number): ApiError {
  return new ApiError({
    type: 'about:blank',
    title: 'Too many requests',
    status: 429,
    code: 'rate_limited',
    detail: 'Too many requests. Try again later.',
    retry_after_sec: retryAfterSec,
  });
}

function oneLine(field: string, value: unknown, max: number, problems: Field[]): string {
  const text = typeof value === 'string' ? value.trim() : '';
  if ([...text].length > max || hasControl(text)) {
    problems.push({ field, message: `must have at most ${max} characters on one line` });
  }
  return text;
}

function createReport(ctx: Ctx): Reply<ReportReceipt> {
  const s = stateOf(ctx.world);
  const recent = s.reports.filter((report) => report.at > ctx.now - HOUR);
  const oldest = recent[0];
  if (recent.length >= REPORTS_PER_HOUR && oldest) {
    throw rateLimited(Math.max(1, Math.ceil((oldest.at + HOUR - ctx.now) / 1000)));
  }
  const body = bodyObject(ctx);
  const problems: Field[] = [];
  const kind = typeof body.kind === 'string' ? body.kind : '';
  if (!REPORT_KINDS.includes(kind))
    problems.push({ field: 'kind', message: `must be one of: ${REPORT_KINDS.join(', ')}` });
  const contact = oneLine('contact', body.contact, MAX_CONTACT, problems);
  const subject = oneLine('subject', body.subject, MAX_SUBJECT, problems);
  const message = typeof body.message === 'string' ? body.message.trim() : '';
  if ([...message].length > MAX_MESSAGE) {
    problems.push({ field: 'message', message: `must have at most ${MAX_MESSAGE} characters` });
  } else if ([...message].some((char) => char.charCodeAt(0) < 0x20 && !'\n\r\t'.includes(char))) {
    problems.push({ field: 'message', message: 'must not contain control characters' });
  } else if (message === '' && subject === '') {
    problems.push({
      field: 'message',
      message: 'say what the report is about: subject or message is required',
    });
  }
  if (problems.length > 0) throw validation(problems, 'The report is not valid.');
  const id = nextRng(ctx, s, 'report').uuid();
  s.reports.push({ id, kind, contact, subject, message, at: ctx.now });
  return { data: { id, status: 'open' } };
}

/** Reports filed in this demo, oldest first. For tests. */
export function demoReports(world: World): readonly StoredReport[] {
  return stateOf(world).reports;
}

export const ME_ACCOUNT_ROUTES: DemoRoute[] = [
  ['GET', `${PUBLIC}/me/api-keys`, listKeys],
  ['POST', `${PUBLIC}/me/api-keys`, createKey],
  ['DELETE', `${PUBLIC}/me/api-keys/:id`, revokeKey],
  ['POST', `${PUBLIC}/me/api-keys/:id/rotate`, rotateKey],
  ['GET', `${PUBLIC}/me/notifications/channels`, listChannels],
  ['POST', `${PUBLIC}/me/notifications/channels`, createChannel],
  ['PATCH', `${PUBLIC}/me/notifications/channels/:id`, updateChannel],
  ['DELETE', `${PUBLIC}/me/notifications/channels/:id`, deleteChannel],
  ['POST', `${PUBLIC}/me/notifications/channels/:id/verify`, verifyChannel],
  ['POST', `${PUBLIC}/me/notifications/channels/:id/confirm`, confirmChannel],
  ['GET', `${PUBLIC}/me/notifications/rules`, listRules],
  ['POST', `${PUBLIC}/me/notifications/rules`, createRule],
  ['PATCH', `${PUBLIC}/me/notifications/rules/:id`, updateRule],
  ['DELETE', `${PUBLIC}/me/notifications/rules/:id`, deleteRule],
  ['POST', `${PUBLIC}/reports`, createReport],
];

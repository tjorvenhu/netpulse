/**
 * Admin lists and documents whose shape the contract does not define yet (AdminRecordResource
 * and AdminDocumentResource in client.ts). Small flat rows derived from the world, with field
 * names a generic table renders well: id, name, status or state, *_at, country, asn, counts.
 */

import type { AdminNode } from '../types';
import type { AdminRecord } from '../types-additions';
import { derive } from './aggregates';
import { AGENT_VERSIONS } from './catalog';
import { DEMO_LOGIN_EMAIL } from './contract';
import { notFound, type Ctx, type Reply } from './http';
import { listReply, type SortValue } from './lists';
import { arrivedSlot, measurementAt } from './measurements';
import type { IncidentKind, World } from './model';
import { DAY, HOUR, iso, MINUTE, noise, rngFor, round, type Rng } from './rng';
import { freshness } from './routes-public';
import { ADMIN_PERMISSIONS } from './session';

// ---------------------------------------------------------------------------
// Node groups (also used by the node list filter and the node detail)
// ---------------------------------------------------------------------------

export interface NodeGroup {
  id: string;
  name: string;
  source: 'static' | 'rule';
  rule: string;
  match: (node: AdminNode) => boolean;
}

export const NODE_GROUPS: readonly NodeGroup[] = [
  { id: 'grp-anchors', name: 'Anchors', source: 'rule', rule: 'role = anchor', match: (node) => node.role === 'anchor' },
  { id: 'grp-residential', name: 'Residential lines', source: 'rule', rule: 'network_type = RES', match: (node) => node.network_type === 'RES' },
  { id: 'grp-mobile', name: 'Mobile networks', source: 'rule', rule: 'network_type = MOB', match: (node) => node.network_type === 'MOB' },
  { id: 'grp-ipv6', name: 'Working IPv6', source: 'rule', rule: 'has_ipv6 = true', match: (node) => node.has_ipv6 },
  { id: 'grp-beta', name: 'Beta channel', source: 'static', rule: '', match: (node) => node.agent_channel === 'beta' },
  { id: 'grp-platform', name: 'Platform nodes', source: 'rule', rule: 'ownership = platform', match: (node) => node.ownership === 'platform' },
  { id: 'grp-low-trust', name: 'Reduced trust', source: 'rule', rule: 'trust_level = reduced', match: (node) => node.trust_level === 'reduced' },
];

// ---------------------------------------------------------------------------
// Records
// ---------------------------------------------------------------------------

type Builder = (world: World, now: number) => AdminRecord[];

function rows(count: number, world: World, key: string, build: (rng: Rng, index: number) => AdminRecord): AdminRecord[] {
  return Array.from({ length: count }, (_, index) => build(rngFor(world.seed, `record:${key}`, index), index));
}

const ago = (world: World, ms: number): string => iso(world.dayStart - ms);

const STAFF: [name: string, role: string][] = [
  ['Demo Operator', 'administrator'],
  ['Amara Lindqvist', 'super_administrator'],
  ['Tobias Renner', 'administrator'],
  ['Keiko Arai', 'operator'],
  ['Luca Moretti', 'operator'],
  ['Nadia Haddad', 'operator'],
  ['Jonas Vik', 'analyst'],
  ['Priya Raman', 'analyst'],
  ['Elena Sokolova', 'analyst'],
];

function staffEmail(name: string, index: number): string {
  return index === 0 ? DEMO_LOGIN_EMAIL : `${name.toLowerCase().replace(/[^a-z]+/g, '.')}@example.org`;
}

const ROLES: [id: string, name: string, permissions: number, description: string][] = [
  ['contributor', 'Contributor', 3, 'Manages own nodes, keys and notifications.'],
  ['analyst', 'Analyst', 9, 'Reads everything in the operations center. No changes.'],
  ['operator', 'Operator', 15, 'Analyst plus node actions, target review, plans, incidents and campaigns.'],
  ['administrator', 'Administrator', ADMIN_PERMISSIONS.length + 6, 'Operator plus users, settings, releases and enrollment tokens. Second factor required.'],
  ['super_administrator', 'Super administrator', ADMIN_PERMISSIONS.length + 10, 'Everything, including roles, emergency stop reset and key rotation. Second factor required.'],
];

const LOG_LINES: [component: string, level: string, message: string][] = [
  ['ingest', 'info', 'Batch accepted: 412 results from 38 nodes.'],
  ['scheduler', 'info', 'Run finished: 0 assignments added, 3 removed.'],
  ['agentapi', 'warn', 'Signature check failed: timestamp is 140 seconds old.'],
  ['intelligence', 'info', 'Baseline updated for 141 targets.'],
  ['discovery', 'error', 'Sync of source "PeeringDB" failed: HTTP 429 from the source.'],
  ['routing', 'info', 'Collector session restored after 12 seconds.'],
  ['ingest', 'warn', 'Rejected 6 results: started_at is more than 24 hours old.'],
  ['api', 'info', 'Session created for an operator.'],
  ['notify', 'info', 'Delivered 2 notifications for 1 incident.'],
  ['clickhouse', 'info', 'Merged 14 parts of table measurements.'],
];

const AUDIT_ACTIONS: [action: string, object: string][] = [
  ['node.pause', 'node'],
  ['node.quarantine', 'node'],
  ['node.approve', 'node'],
  ['target.review', 'target'],
  ['plan.activate', 'plan'],
  ['incident.update', 'incident'],
  ['user.login', 'session'],
  ['settings.update', 'settings'],
  ['enrollment_token.create', 'enrollment-token'],
  ['saved_view.create', 'saved-view'],
];

const ANOMALY_KINDS = ['latency_above_baseline', 'loss_above_baseline', 'node_loss', 'dns_error_share', 'ipv6_below_ipv4'];

/** The anomaly that opens an incident of this kind. Other incidents can start from any of them. */
const ANOMALY_KIND: Partial<Record<IncidentKind, string>> = {
  isp_outage: 'node_loss',
  dns_degradation: 'dns_error_share',
  routing_anomaly: 'origin_change',
};

const docAddress = (rng: Rng): string => `${rng.pick(['192.0.2', '198.51.100', '203.0.113'])}.${rng.int(1, 254)}`;

const BUILDERS: Record<string, Builder> = {
  'node-groups': (world) =>
    NODE_GROUPS.map((group, index) => ({
      id: group.id,
      name: group.name,
      source: group.source,
      rule: group.rule,
      members: world.nodes.filter(group.match).length,
      updated_at: ago(world, (index * 9 + 4) * DAY),
    })),

  policies: (world) =>
    [
      ['Built-in default', 0, 'all nodes', 9],
      ['Residential nodes: light profile', 20, 'group Residential lines', 3],
      ['Mobile networks: 200 MB per day', 30, 'group Mobile networks', 2],
      ['Anchors: full profile', 40, 'group Anchors', 4],
      ['Beta channel: early updates', 50, 'group Beta channel', 1],
      ['Reduced trust: no reference targets', 60, 'group Reduced trust', 2],
    ].map(([name, priority, scope, settings], index) => ({
      id: `pol-${rngFor(world.seed, 'policy', index).hex(8)}`,
      name: name as string,
      status: 'active',
      priority: priority as number,
      scope: scope as string,
      settings: settings as number,
      updated_at: ago(world, (index * 17 + 6) * DAY),
    })),

  'enrollment-tokens': (world) =>
    rows(5, world, 'enrollment', (rng, index) => ({
      id: `enr-${rng.hex(8)}`,
      name: ['Community sign-up', 'Platform anchors 2026', 'University partners', 'Hackathon Berlin', 'Mobile probes pilot'][index] ?? 'Token',
      // Only the first characters are stored readable. The token itself is never shown again.
      token: `npe_${rng.hex(4)}…`,
      status: index === 3 ? 'expired' : index === 4 ? 'revoked' : 'active',
      uses: rng.int(0, 180),
      max_uses: index === 0 ? null : rng.pick([50, 100, 250]),
      expires_at: index === 3 ? ago(world, 12 * DAY) : iso(world.dayStart + rng.int(20, 200) * DAY),
      created_at: ago(world, rng.int(30, 300) * DAY),
    })),

  regions: (world) => {
    const perRegion = new Map<string, { name: string; country: string | null; nodes: number; online: number; asns: Set<number> }>();
    for (const node of world.nodes) {
      const entry = perRegion.get(node.region_code) ?? { name: node.region_name, country: node.country, nodes: 0, online: 0, asns: new Set<number>() };
      entry.nodes += 1;
      if (node.status === 'online') entry.online += 1;
      if (node.asn !== null) entry.asns.add(node.asn);
      perRegion.set(node.region_code, entry);
    }
    return [...perRegion.entries()].map(([id, entry]) => ({
      id,
      name: entry.name,
      country: entry.country,
      nodes: entry.nodes,
      nodes_online: entry.online,
      asns: entry.asns.size,
    }));
  },

  networks: (world) => {
    const derived = derive(world);
    return derived.networks.map((network) => ({
      id: `as${network.asn}`,
      asn: network.asn,
      name: network.name,
      country: network.country,
      network_type: network.network_type,
      nodes: derived.perAsn.get(network.asn)?.nodes ?? 0,
      nodes_online: network.nodes_online,
      state: network.state,
    }));
  },

  jobs: (world, now) =>
    rows(12, world, 'jobs', (rng, index) => {
      const open = index < 4;
      const status = index < 2 ? 'queued' : open ? 'running' : rng.chance(0.15) ? 'failed' : 'done';
      // A job that waits or runs is minutes old. Finished jobs lie before the start of the day.
      const created = open
        ? Math.floor(now / MINUTE) * MINUTE - (index * 6 + rng.int(1, 5)) * MINUTE
        : world.dayStart - (index * 5 + 1) * HOUR - rng.int(0, 59) * MINUTE;
      const target = rng.pick(world.targets.filter((entry) => entry.admin.status === 'approved'));
      return {
        id: `job-${rng.hex(8)}`,
        name: `${rng.pick(['Traceroute', 'DNS check', 'TLS check', 'Ping burst'])} to ${target.admin.name}`,
        status,
        nodes: rng.int(5, 80),
        results: status === 'queued' ? 0 : rng.int(20, 900),
        created_at: iso(created),
        finished_at: open ? null : iso(created + rng.int(2, 20) * MINUTE),
        created_by: rng.pick(STAFF)[0],
      };
    }),

  campaigns: (world) =>
    [
      ['IPv6 parity in residential networks', 'running', 'http'],
      ['Root server reachability from Africa', 'running', 'dns'],
      ['Latency to cloud regions, quarter 4', 'scheduled', 'ping'],
      ['TLS versions of public resolvers', 'finished', 'tls'],
    ].map(([name, status, type], index) => {
      const rng = rngFor(world.seed, 'campaign', index);
      return {
        id: `cmp-${rng.hex(8)}`,
        name: name as string,
        status: status as string,
        measurement_type: type as string,
        nodes: rng.int(40, 900),
        targets: rng.int(5, 60),
        starts_at: status === 'scheduled' ? iso(world.dayStart + 6 * DAY) : ago(world, rng.int(10, 60) * DAY),
        ends_at: status === 'finished' ? ago(world, rng.int(1, 9) * DAY) : iso(world.dayStart + rng.int(10, 50) * DAY),
      };
    }),

  assignments: (world) => {
    const targets = world.targets.filter((target) => target.nodes > 0);
    return rows(200, world, 'assignments', (rng) => {
      const node = world.nodes[rng.int(0, world.nodes.length - 1)];
      const target = rng.pick(targets);
      const plan = world.plans.find((entry) => entry.target_selector.categories?.includes(target.admin.category)) ?? world.plans[0];
      return {
        id: `asg-${rng.hex(10)}`,
        node: node?.name ?? '',
        country: node?.country ?? null,
        asn: node?.asn ?? null,
        target: target.admin.name,
        plan: plan?.name ?? '',
        measurement_type: plan?.measurement_type ?? 'ping',
        interval_sec: plan?.interval_sec ?? 300,
        bucket: plan?.bucket ?? 'regional',
        score: round(rng.float(0.35, 0.99), 2),
        created_at: ago(world, rng.int(1, 600) * HOUR),
      };
    });
  },

  providers: (world) => {
    const perProvider = new Map<string, { id: string; targets: number; categories: Set<string> }>();
    for (const target of world.targets) {
      const provider = target.admin.provider;
      if (!provider) continue;
      const entry = perProvider.get(provider.name) ?? { id: provider.id, targets: 0, categories: new Set<string>() };
      entry.targets += 1;
      entry.categories.add(target.admin.category);
      perProvider.set(provider.name, entry);
    }
    return [...perProvider.entries()].map(([name, entry]) => ({
      id: entry.id,
      name,
      status: 'active',
      targets: entry.targets,
      categories: [...entry.categories].join(', '),
    }));
  },

  entities: (world) =>
    world.targets.flatMap((target) =>
      target.admin.entity
        ? [
            {
              id: target.admin.entity.id,
              name: target.admin.entity.name,
              kind: target.admin.entity.kind,
              country: target.admin.country,
              asn: target.admin.asn,
              source: target.admin.source?.name ?? 'Manual entry',
            },
          ]
        : [],
    ),

  blocklist: (world) =>
    [
      ['198.51.100.0/24', 'prefix', 'The holder asked not to be measured.'],
      ['2001:db8:dead::/48', 'prefix', 'The holder asked not to be measured.'],
      ['*.internal.example', 'domain', 'Private name space, not reachable from the Internet.'],
      ['203.0.113.64/26', 'prefix', 'Abuse report: the operator counts probes as an attack.'],
      ['status.blocked.example', 'domain', 'Opt-out by the operator.'],
      ['192.0.2.128/25', 'prefix', 'Reserved for a partner test.'],
    ].map(([pattern, kind, reason], index) => ({
      id: `blk-${rngFor(world.seed, 'blocklist', index).hex(8)}`,
      pattern: pattern as string,
      kind: kind as string,
      reason: reason as string,
      created_at: ago(world, (index * 23 + 8) * DAY),
      created_by: STAFF[(index % 5) + 1]?.[0] ?? '',
    })),

  'discovery/sources': (world) =>
    [
      ['PeeringDB', 'failing', 5 * HOUR + 50 * MINUTE, 1840, 'PeeringDB acceptable use policy'],
      ['IANA root zone database', 'ok', 2 * HOUR, 1462, 'Public domain'],
      ['RIPEstat', 'ok', 40 * MINUTE, 601, 'RIPE NCC terms of service'],
      ['Cloud provider region lists', 'ok', 9 * HOUR, 46, 'Public documentation'],
      ['Manual entries', 'ok', 3 * DAY, 38, 'Own data'],
    ].map(([name, status, age, entities, license], index) => ({
      id: `src-${rngFor(world.seed, 'discovery-source', index).hex(8)}`,
      name: name as string,
      status: status as string,
      last_success_at: ago(world, age as number),
      entities: entities as number,
      license: license as string,
    })),

  'discovery/runs': (world) =>
    rows(24, world, 'discovery-runs', (rng, index) => {
      const source = ['PeeringDB', 'IANA root zone database', 'RIPEstat', 'Cloud provider region lists'][index % 4] ?? 'RIPEstat';
      const failed = source === 'PeeringDB' && index < 12;
      const started = (index * 2 + 1) * HOUR;
      return {
        id: `run-${rng.hex(8)}`,
        source,
        status: failed ? 'failed' : 'ok',
        started_at: ago(world, started),
        finished_at: ago(world, started - rng.int(1, 6) * MINUTE),
        found: failed ? 0 : rng.int(40, 1800),
        added: failed ? 0 : rng.int(0, 4),
        changed: failed ? 0 : rng.int(0, 12),
        detail: failed ? 'HTTP 429 from the source.' : '',
      };
    }),

  anomalies: (world) =>
    rows(40, world, 'anomalies', (rng, index) => {
      const incident = index < 9 ? world.incidents[index % 3] : rng.chance(0.4) ? rng.pick(world.incidents) : undefined;
      const network = rng.pick(world.networks);
      return {
        id: `ano-${rng.hex(10)}`,
        at: ago(world, index * 37 * MINUTE + rng.int(0, 30) * MINUTE),
        kind: (incident ? ANOMALY_KIND[incident.kind] : undefined) ?? rng.pick(ANOMALY_KINDS),
        subject: incident?.summary.title ?? `AS${network.asn} ${network.name}`,
        country: incident?.summary.affected_countries[0] ?? network.country,
        asn: incident?.summary.affected_asns[0] ?? network.asn,
        deviation: round(rng.float(2.1, 9.5), 1),
        nodes: rng.int(3, 60),
        state: incident ? 'linked' : rng.chance(0.5) ? 'open' : 'dismissed',
        incident: incident?.summary.public_id ?? null,
      };
    }),

  'routing/watchlist': (world) =>
    rows(8, world, 'watchlist', (rng, index) => {
      const network = rng.pick(world.networks.filter((entry) => !entry.real));
      const first = index === 0;
      return {
        id: `wl-${rng.hex(8)}`,
        prefix: first ? '203.0.113.0/24' : rng.chance(0.3) ? `2001:db8:${rng.hex(4)}::/48` : `${rng.pick(['192.0.2', '198.51.100'])}.${rng.pick([0, 64, 128, 192])}/26`,
        expected_origin_asn: first ? 64500 : network.asn,
        name: first ? 'Documentation prefix' : network.name,
        state: first ? 'origin_changed' : 'as_expected',
        note: first ? 'Linked to an open incident.' : '',
        created_at: ago(world, rng.int(20, 400) * DAY),
      };
    }),

  'external-status': (world) => {
    const outage = world.outage.network;
    const invented = world.networks.filter((network) => !network.real && network.asn !== outage.asn).slice(0, 7);
    return [outage, ...invented].map((network, index) => ({
      id: `ext-${rngFor(world.seed, 'external-status', index).hex(8)}`,
      provider: network.name,
      status: index === 0 ? 'investigating' : 'operational',
      title: index === 0 ? 'Fiber cut on the backbone' : 'All systems operational',
      url: `${network.website.replace('www.', 'status.')}`,
      updated_at: index === 0 ? iso(world.outage.startMs + 42 * MINUTE) : ago(world, (index * 7 + 2) * HOUR),
    }));
  },

  releases: (world) =>
    AGENT_VERSIONS.map((entry, index) => ({
      id: `rel-${entry.version}`,
      version: entry.version,
      channel: 'stable',
      status: index === 0 ? 'current' : index === AGENT_VERSIONS.length - 1 ? 'unsupported' : 'supported',
      nodes: derive(world).versions.find((version) => version.version === entry.version)?.nodes ?? 0,
      released_at: ago(world, (index * 46 + 12) * DAY),
      notes: ['Shorter DNS timeouts, fix for IPv6 only hosts.', 'QUIC measurements behind a capability flag.', 'Plan signature check moved before parsing.', 'Last release of the 1.2 line.'][index] ?? '',
    })),

  rollouts: (world) => {
    const total = world.nodes.length;
    return [
      ['1.4.2', 'running', 'stage 3 of 4', 0.62],
      ['1.4.1', 'finished', 'stage 4 of 4', 1],
      ['1.3.7', 'finished', 'stage 4 of 4', 1],
      ['1.5.0-beta.2', 'paused', 'stage 1 of 4', 0.04],
    ].map(([version, status, stage, share], index) => ({
      id: `rol-${rngFor(world.seed, 'rollout', index).hex(8)}`,
      version: version as string,
      status: status as string,
      stage: stage as string,
      percent: Math.round((share as number) * 100),
      nodes_updated: Math.round(total * (share as number)),
      nodes_total: total,
      started_at: ago(world, (index * 44 + 3) * DAY),
    }));
  },

  queues: (world, now) =>
    [
      ['results.raw', 3],
      ['results.enriched', 2],
      ['anomalies', 1],
      ['notifications', 1],
      ['routing.updates', 2],
    ].map(([stream, consumers], index) => {
      const pending = Math.round(noise(world.seed, `queue:${stream}`, Math.floor(now / 5000)) * (index === 0 ? 900 : 120));
      return {
        id: stream as string,
        stream: stream as string,
        pending,
        consumers: consumers as number,
        lag_sec: round(pending / 180, 1),
        redelivered: Math.round(pending * 0.004),
      };
    }),

  logs: (world, now) =>
    rows(150, world, 'logs', (rng, index) => {
      const slot = Math.floor(now / (20 * 1000)) - index;
      const line = rngFor(world.seed, 'log-line', slot).pick(LOG_LINES);
      return {
        id: `log-${slot}`,
        at: iso(slot * 20 * 1000 + rng.int(0, 19_000)),
        level: line[1],
        component: line[0],
        message: line[2],
      };
    }),

  registrations: (world) =>
    world.nodes
      .filter((node) => node.status === 'pending')
      .slice(0, 40)
      .map((node) => ({
        id: node.id,
        name: node.name,
        status: 'pending',
        country: node.country,
        asn: node.asn,
        network_type: node.network_type,
        agent_version: node.agent_version,
        owner: node.owner?.label ?? null,
        registered_at: node.registered_at,
      })),

  reports: (world) =>
    [
      ['opt_out', 'open', 'lg.rivena-net.example', 'Operator asks to stop HTTP checks.'],
      ['abuse', 'open', '203.0.113.77', 'Recipient counts probes as a port scan.'],
      ['opt_out', 'done', 'resolver.northlight.example', 'Operator asks for at most 1 query per minute.'],
      ['abuse', 'done', '198.51.100.12', 'Complaint about traceroutes. Rate was within the limit.'],
      ['correction', 'open', 'Node location', 'A contributor reports a wrong country for a node.'],
      ['opt_out', 'rejected', 'www.example.org', 'Sender could not show control over the host.'],
    ].map(([kind, status, subject, summary], index) => ({
      id: `rep-${rngFor(world.seed, 'report', index).hex(8)}`,
      kind: kind as string,
      status: status as string,
      subject: subject as string,
      summary: summary as string,
      contact: `reporter${index + 1}@example.org`,
      received_at: ago(world, (index * 41 + 5) * HOUR),
    })),

  users: (world) =>
    STAFF.map(([name, role], index) => {
      const rng = rngFor(world.seed, 'user', index);
      return {
        id: rng.uuid(),
        email: staffEmail(name, index),
        display_name: name,
        role,
        mfa_enabled: role !== 'analyst' || rng.chance(0.5),
        status: index === 8 ? 'invited' : 'active',
        last_login_at: index === 8 ? null : ago(world, index * 7 * HOUR + rng.int(0, 50) * MINUTE),
        created_at: ago(world, rng.int(40, 600) * DAY),
      };
    }),

  roles: () =>
    ROLES.map(([id, name, permissions, description]) => ({
      id,
      name,
      users: id === 'contributor' ? 300 : STAFF.filter((entry) => entry[1] === id).length,
      permissions,
      description,
    })),

  'api-keys': (world) =>
    rows(6, world, 'api-keys', (rng, index) => ({
      id: `key-${rng.hex(8)}`,
      name: ['Status page', 'Research export', 'Grafana', 'Partner dashboard', 'Old integration', 'CI smoke test'][index] ?? 'Key',
      // The prefix identifies the key. The secret is shown once at creation and not stored.
      prefix: `np_${rng.hex(6)}`,
      owner: STAFF[(index % 6) + 1]?.[0] ?? '',
      scope: index === 1 ? 'read, export' : 'read',
      status: index === 4 ? 'revoked' : 'active',
      last_used_at: index === 4 ? ago(world, 80 * DAY) : ago(world, rng.int(1, 600) * MINUTE),
      created_at: ago(world, rng.int(30, 400) * DAY),
      expires_at: index % 2 === 0 ? iso(world.dayStart + rng.int(30, 300) * DAY) : null,
    })),

  'audit-logs': (world) =>
    rows(120, world, 'audit', (rng, index) => {
      const [action, object] = rng.pick(AUDIT_ACTIONS);
      const staff = rng.pick(STAFF.slice(0, 6));
      const node = world.nodes[rng.int(0, world.nodes.length - 1)];
      return {
        id: `aud-${rng.hex(10)}`,
        at: ago(world, index * 53 * MINUTE + rng.int(0, 50) * MINUTE),
        actor: staffEmail(staff[0], STAFF.indexOf(staff)),
        action,
        object: object === 'node' ? (node?.name ?? 'node') : object,
        ip: docAddress(rng),
      };
    }),

  'notifications/channels': (world) =>
    [
      ['Operations mailbox', 'email', 'ops@example.org', 'active'],
      ['On-call webhook', 'webhook', 'https://hooks.example.org/…', 'active'],
      ['Status page', 'webhook', 'https://status.example.org/…', 'active'],
      ['Old pager', 'email', 'pager@example.org', 'disabled'],
    ].map(([name, kind, target, status], index) => ({
      id: `chn-${rngFor(world.seed, 'channel', index).hex(8)}`,
      name: name as string,
      kind: kind as string,
      target: target as string,
      status: status as string,
      last_delivery_at: status === 'disabled' ? null : ago(world, (index * 3 + 1) * HOUR),
    })),

  'notifications/rules': (world) =>
    [
      ['Major incidents', 'major', 'On-call webhook', 'all incidents'],
      ['Platform problems', 'minor', 'On-call webhook', 'category measurement_infrastructure'],
      ['Daily summary', 'informational', 'Operations mailbox', 'all incidents'],
      ['Routing anomalies on the watchlist', 'minor', 'Operations mailbox', 'category routing_anomaly'],
      ['Public status page', 'moderate', 'Status page', 'confirmed incidents'],
    ].map(([name, severity, channel, scope], index) => ({
      id: `rul-${rngFor(world.seed, 'rule', index).hex(8)}`,
      name: name as string,
      status: 'active',
      severity_min: severity as string,
      channel: channel as string,
      scope: scope as string,
      updated_at: ago(world, (index * 19 + 2) * DAY),
    })),
};

export const RECORD_RESOURCES: readonly string[] = Object.keys(BUILDERS);

/** Resources that follow the clock or the live state of the world. They are built per request. */
const LIVE = new Set(['queues', 'logs', 'jobs', 'regions', 'networks', 'registrations', 'node-groups', 'releases']);

function scalars(row: AdminRecord): SortValue[] {
  return Object.values(row).filter(
    (value): value is string | number => typeof value === 'string' || typeof value === 'number',
  );
}

/** The unfiltered rows of a resource. Other handlers use them to stay in agreement with the lists. */
export function recordRows(world: World, now: number, resource: string): AdminRecord[] {
  const build = BUILDERS[resource];
  if (!build) throw notFound('There is no list with this name.');
  if (LIVE.has(resource)) return build(world, now);
  let list = world.records.get(resource);
  if (!list) {
    list = build(world, now);
    world.records.set(resource, list);
  }
  return list;
}

export function records(resource: string): (ctx: Ctx) => Reply<AdminRecord[]> {
  return (ctx) => {
    const list = recordRows(ctx.world, ctx.now, resource);
    const first = list[0];
    const filters = Object.fromEntries(
      Object.keys(first ?? {})
        .filter((key) => key !== 'id' && key !== 'q')
        .map((key) => [key, (row: AdminRecord, values: string[]) => values.some((value) => String(row[key]).toLowerCase() === value.toLowerCase())]),
    );
    return listReply(list, ctx.query, { filters, search: scalars });
  };
}

// ---------------------------------------------------------------------------
// Documents
// ---------------------------------------------------------------------------

type DocumentBuilder = (ctx: Ctx) => Record<string, unknown>;

const DOCUMENTS: Record<string, DocumentBuilder> = {
  correlation: ({ world, now }) => ({
    state: 'running',
    enabled: true,
    last_run_at: iso(Math.floor(now / MINUTE) * MINUTE),
    window_sec: 300,
    min_distinct_asns: 3,
    open_incidents: world.incidents.filter((incident) => incident.endMs === null).length,
    anomalies_last_hour: 14,
    suppressed_as_platform_problem_last_24h: 0,
    rules: {
      node_loss_in_one_network: 'enabled',
      latency_against_baseline: 'enabled',
      loss_against_baseline: 'enabled',
      error_share: 'enabled',
      ipv6_against_ipv4: 'enabled',
      origin_change: 'enabled',
      target_unreachable: 'enabled',
      platform_check: 'enabled',
    },
  }),

  pipeline: (ctx) => {
    const { world, now } = ctx;
    const derived = derive(world);
    const lag = freshness(ctx).lag_sec;
    return {
      state: 'operational',
      ingest_lag_sec: lag,
      queue_depth: Math.round(noise(world.seed, 'queue:results.raw', Math.floor(now / 5000)) * 900),
      results_per_sec: round(derived.perMin / 60, 1),
      batches_per_min: Math.round(derived.online * 1.3),
      rejected_last_hour: 41,
      duplicates_last_hour: 118,
      last_insert_at: iso(now - (lag ?? 6) * 1000),
      last_result_slot_at: measurementAt(world, arrivedSlot(now))?.received_at ?? null,
      stages: { agent_api: 'operational', queue: 'operational', enrichment: 'operational', clickhouse_writer: 'operational', rollups: 'operational' },
    };
  },

  storage: ({ world }) => {
    const rng = rngFor(world.seed, 'storage');
    const clickhouse = rng.int(310, 380) * 1e9;
    return {
      postgres_bytes: rng.int(18, 26) * 1e8,
      clickhouse_bytes: clickhouse,
      clickhouse_rows: rng.int(58, 66) * 1e9,
      compression_ratio: round(rng.float(10.5, 12.5), 1),
      growth_bytes_day: Math.round(clickhouse / 240),
      disk_free_bytes: rng.int(900, 1400) * 1e9,
      retention: { raw_days: 30, rollup_1m_days: 90, rollup_5m_days: 180, rollup_1h_days: 730, rollup_1d_days: 3650 },
    };
  },

  settings: () => ({
    brand_name: 'NetPulse',
    default_locale: 'en',
    demo_mode: true,
    public_registration: true,
    session_hours: 8,
    second_factor_required_for: 'administrator, super_administrator',
    agent: {
      latest_version: AGENT_VERSIONS[0]?.version ?? '',
      default_channel: 'stable',
      heartbeat_interval_sec: 45,
      plan_validity_hours: 6,
    },
    limits: { public_points_per_series: 500, public_series_per_query: 20, query_timeout_sec: 10 },
  }),

  trust: ({ world }) => {
    const levels: Record<string, number> = { trusted: 0, reduced: 0, quarantined: 0, pending: 0, revoked: 0 };
    const bands: Record<string, number> = { '0 to 19': 0, '20 to 39': 0, '40 to 59': 0, '60 to 79': 0, '80 to 100': 0 };
    const names = Object.keys(bands);
    const scores: number[] = [];
    for (const node of world.nodes) {
      levels[node.trust_level] = (levels[node.trust_level] ?? 0) + 1;
      const name = names[Math.min(4, Math.floor(node.trust_score / 20))];
      if (name) bands[name] = (bands[name] ?? 0) + 1;
      scores.push(node.trust_score);
    }
    scores.sort((a, b) => a - b);
    return {
      computed_at: iso(world.dayStart - 10 * MINUTE),
      nodes_scored: scores.length,
      mean_score: round(scores.reduce((a, b) => a + b, 0) / Math.max(1, scores.length), 1),
      median_score: scores[Math.floor(scores.length / 2)] ?? null,
      suspicious_clusters: world.community.contributors.filter((contributor) => contributor.flags.some((flag) => flag.code === 'same_prefix_cluster')).length,
      levels,
      score_distribution: bands,
    };
  },
};

export const DOCUMENT_RESOURCES: readonly string[] = Object.keys(DOCUMENTS);

export function documentData(ctx: Ctx, resource: string): Record<string, unknown> {
  const build = DOCUMENTS[resource];
  if (!build) throw notFound('There is no document with this name.');
  return build(ctx);
}

export function document(resource: string): (ctx: Ctx) => Reply<Record<string, unknown>> {
  return (ctx) => ({ data: documentData(ctx, resource) });
}

'use client';

import type { ReactNode } from 'react';

import type { NeedLevel as NeedLevelValue, NodeStatus, ObservedState, Severity } from '@netpulse/api-client';
import { renderText, type Formatters, type TextValue, type Translator } from '@netpulse/i18n';
import {
  AsnLabel,
  CountryLabel,
  NeedLevel,
  NoData,
  NodeStatusText,
  SeverityTag,
  StatusText,
  Tag,
  TimeAgo,
  Value,
} from '@netpulse/ui';

import type { Messages } from '@/i18n/dictionaries';

/**
 * Generic rendering of API fields. The generic tables and document views of the operations
 * center use it for every value, so a field looks the same on every page: a status has its
 * mark, a time is relative with the exact stamp on hover, a missing value says "no data".
 */

export type FieldContext = { t: Translator<Messages>; fmt: Formatters };

const OBSERVED = new Set<string>(['operational', 'degraded', 'outage', 'unknown', 'insufficient_data']);
const NODE_STATUS = new Set<string>([
  'pending',
  'online',
  'offline',
  'maintenance',
  'updating',
  'quarantined',
  'revoked',
  'retired',
]);
const SEVERITY = new Set<string>(['informational', 'minor', 'moderate', 'major', 'critical']);
const NEED = new Set<string>(['none', 'low', 'medium', 'high', 'critical']);
const NETWORK_TYPES = new Set<string>(['DC', 'RES', 'MOB', 'ENT', 'EDU', 'UNK']);
const MONO_KEYS = new Set<string>([
  'id',
  'public_id',
  'host',
  'ipv4',
  'ipv6',
  'prefix',
  'version',
  'agent_version',
  'commit',
  'fingerprint',
  'slug',
  'key',
  'code',
  'handle',
  'error_class',
  'measurement_type',
  'type',
]);

/** Namespaces of the shared vocabulary a string value of a field may belong to. */
const VOCABULARY: Record<string, readonly string[]> = {
  status: ['state.incident', 'state.targetStatus', 'state.planStatus', 'state.node'],
  category: ['state.targetCategory', 'state.category', 'state.achievementCategory'],
  bucket: ['state.bucket'],
  rpki: ['state.rpki'],
  kind: ['state.routing'],
  reason_code: ['state.needReason'],
  trust_level: ['state.trust'],
  health: ['state.health'],
  ownership: ['state.ownership'],
  role: ['state.role'],
  impact: ['state.impact'],
};

/** Last segment of a field path, or the one before a trailing "name" or "label". */
export function labelKey(path: string): string {
  const parts = path.split('.');
  const last = parts[parts.length - 1] ?? path;
  if ((last === 'name' || last === 'label') && parts.length > 1) return parts[parts.length - 2] ?? last;
  return last;
}

/** "nodes_per_target" becomes "Nodes per target". */
export function humanize(key: string): string {
  const words = key.replace(/[_.-]+/g, ' ').trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** Translated label of a field, falling back to the field name in plain words. */
export function fieldLabel(path: string, t: Translator<Messages>): string {
  const key = labelKey(path);
  return t.dynamic(`fields.${key}`, undefined, humanize(key));
}

export function getPath(row: unknown, path: string): unknown {
  let node: unknown = row;
  for (const part of path.split('.')) {
    if (typeof node !== 'object' || node === null) return undefined;
    node = (node as Record<string, unknown>)[part];
  }
  return node;
}

export function isNumericField(key: string, value: unknown): boolean {
  return typeof value === 'number' && key !== 'asn' && key !== 'origin_asn' && key !== 'ip_version';
}

export function isMonoField(key: string): boolean {
  return MONO_KEYS.has(key);
}

function numberCell(key: string, value: number): ReactNode {
  if (key.endsWith('_ms')) return <Value value={value} unit="ms" />;
  if (key.endsWith('_pct')) return <Value value={value} unit="percent" />;
  if (key.includes('bytes')) return <Value value={value} unit="bytes" />;
  if (key.endsWith('_per_sec')) return <Value value={value} unit="per_sec" />;
  if (key.endsWith('_sec') || key === 'uptime') return <Value value={value} unit="duration" />;
  if (
    key.endsWith('_rate') ||
    key.endsWith('_share') ||
    key.includes('rate_') ||
    key.includes('share_') ||
    key === 'share' ||
    key === 'confidence' ||
    key === 'budget_used' ||
    key === 'ratio'
  ) {
    return <Value value={value} unit="ratio" />;
  }
  return Number.isInteger(value) ? <Value value={value} unit="integer" /> : <Value value={value} unit="decimal" />;
}

function objectCell(value: Record<string, unknown>, ctx: FieldContext): ReactNode {
  const text = value.label ?? value.name ?? value.title ?? value.text;
  if (typeof text === 'string') return text;
  const entries = Object.entries(value).filter(([, entry]) => entry !== null && typeof entry !== 'object');
  if (entries.length === 0) return <NoData />;
  return (
    <span className="np-mono">
      {entries
        .slice(0, 4)
        .map(([key, entry]) => `${key}=${typeof entry === 'number' ? ctx.fmt.number(entry) : String(entry)}`)
        .join(' ')}
      {entries.length > 4 ? ' …' : ''}
    </span>
  );
}

/**
 * Renders one value of a field. `row` gives access to sibling fields (the name next to an AS
 * number, for example).
 */
export function renderField(path: string, value: unknown, row: unknown, ctx: FieldContext): ReactNode {
  const key = path.split('.').pop() ?? path;
  const { t } = ctx;

  if (value === null || value === undefined || value === '') return <NoData />;

  if (typeof value === 'boolean') return value ? t('records.yes') : t('records.no');

  if (typeof value === 'number') {
    if (key === 'asn' || key === 'origin_asn' || key === 'previous_origin_asn') {
      const sibling = getPath(row, 'as_name') ?? getPath(row, 'origin_name');
      return <AsnLabel asn={value} name={typeof sibling === 'string' ? sibling : null} />;
    }
    if (key === 'ip_version') return value === 0 ? <NoData /> : <span className="np-mono">v{value}</span>;
    return numberCell(key, value);
  }

  if (typeof value === 'string') {
    if (key === 'country' && /^[A-Za-z]{2}$/.test(value)) return <CountryLabel code={value} />;
    if (key === 'at' || key.endsWith('_at') || key === 'online_since') return <TimeAgo at={value} />;
    if (key === 'severity' && SEVERITY.has(value)) return <SeverityTag severity={value as Severity} />;
    if (key === 'level' || key === 'need_level') {
      if (NEED.has(value)) return <NeedLevel level={value as NeedLevelValue} />;
    }
    if (key === 'state' && OBSERVED.has(value)) return <StatusText state={value as ObservedState} />;
    if (key === 'status' && (NODE_STATUS.has(value) || (value === 'degraded' && getPath(row, 'agent_version') !== undefined))) {
      if (getPath(row, 'trust_level') !== undefined || getPath(row, 'agent_version') !== undefined) {
        return <NodeStatusText status={value as NodeStatus} />;
      }
    }
    if (key === 'network_type' && NETWORK_TYPES.has(value)) {
      return (
        <Tag mono title={t.dynamic(`state.networkType.${value}`)}>
          {value}
        </Tag>
      );
    }
    // Generated sentences of the server (incident titles, routing summaries) carry a key form in
    // the sibling field "<name>_text".
    if (key === 'title' || key === 'summary') {
      return renderText(t, getPath(row, `${path}_text`) as TextValue | null | undefined, value);
    }
    for (const namespace of VOCABULARY[key] ?? []) {
      if (t.has(`${namespace}.${value}`)) return t.dynamic(`${namespace}.${value}`);
    }
    return value;
  }

  if (Array.isArray(value)) {
    if (value.length === 0) return <NoData />;
    if (value.every((entry) => typeof entry === 'string' || typeof entry === 'number')) {
      return value.join(', ');
    }
    return value
      .map((entry) => {
        if (typeof entry !== 'object' || entry === null) return String(entry);
        const record = entry as Record<string, unknown>;
        return String(record.label ?? record.name ?? record.text ?? record.code ?? record.key ?? record.id ?? '');
      })
      .filter(Boolean)
      .join(', ');
  }

  if (typeof value === 'object') return objectCell(value as Record<string, unknown>, ctx);
  return String(value);
}

/** Plain value for sorting on the client. */
export function sortValue(value: unknown): unknown {
  if (value === null || value === undefined) return null;
  if (typeof value === 'object' && !Array.isArray(value)) {
    const record = value as Record<string, unknown>;
    return record.label ?? record.name ?? null;
  }
  if (Array.isArray(value)) return value.length;
  return value;
}

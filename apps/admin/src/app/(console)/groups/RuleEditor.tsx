'use client';

import { Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';

import { toApiError, type NodeGroupPreview } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import {
  Banner,
  Button,
  IconButton,
  Input,
  SegmentedControl,
  Select,
  Tag,
  Textarea,
} from '@netpulse/ui';

import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import local from './groups.module.css';

type FieldKind = 'text' | 'code' | 'enum' | 'int' | 'set' | 'version' | 'bool';
type Op = 'eq' | 'neq' | 'in' | 'not_in' | 'gte' | 'lte' | 'contains' | 'exists';
type FieldName =
  | 'country'
  | 'continent'
  | 'region'
  | 'asn'
  | 'isp'
  | 'tags'
  | 'network_type'
  | 'agent_version'
  | 'capabilities'
  | 'ownership'
  | 'owner'
  | 'trust_level'
  | 'role'
  | 'profile'
  | 'has_ipv6';

const OPS_TEXT: Op[] = ['eq', 'neq', 'in', 'not_in', 'contains', 'exists'];
const OPS_CODE: Op[] = ['eq', 'neq', 'in', 'not_in', 'exists'];
const OPS_ENUM: Op[] = ['eq', 'neq', 'in', 'not_in'];
const OPS_ORDERED: Op[] = ['eq', 'neq', 'in', 'not_in', 'gte', 'lte', 'exists'];
const OPS_SET: Op[] = ['contains', 'in', 'not_in', 'exists'];

/** The rule fields of the server (backend/internal/adminapi/rules) with their operators. */
const FIELDS: Record<FieldName, { kind: FieldKind; ops: Op[]; values?: string[] }> = {
  country: { kind: 'code', ops: OPS_CODE },
  continent: { kind: 'enum', ops: OPS_CODE, values: ['AF', 'AN', 'AS', 'EU', 'NA', 'OC', 'SA'] },
  region: { kind: 'text', ops: OPS_TEXT },
  asn: { kind: 'int', ops: OPS_ORDERED },
  isp: { kind: 'text', ops: OPS_TEXT },
  tags: { kind: 'set', ops: OPS_SET },
  network_type: { kind: 'enum', ops: OPS_ENUM, values: ['DC', 'RES', 'MOB', 'ENT', 'EDU', 'UNK'] },
  agent_version: { kind: 'version', ops: OPS_ORDERED },
  capabilities: { kind: 'set', ops: OPS_SET, values: ['ping', 'dns', 'http', 'tcp', 'tls', 'traceroute', 'ntp', 'quic', 'throughput'] },
  ownership: { kind: 'enum', ops: OPS_ENUM, values: ['platform', 'community', 'enterprise'] },
  owner: { kind: 'code', ops: OPS_CODE },
  trust_level: { kind: 'enum', ops: OPS_ENUM, values: ['pending', 'trusted', 'reduced', 'quarantined', 'revoked'] },
  role: { kind: 'enum', ops: OPS_ENUM, values: ['probe', 'anchor'] },
  profile: { kind: 'enum', ops: OPS_ENUM, values: ['minimal', 'balanced', 'high_performance', 'anchor', 'custom'] },
  has_ipv6: { kind: 'bool', ops: ['eq', 'neq'] },
};

const FIELD_NAMES = Object.keys(FIELDS) as FieldName[];

interface Condition {
  key: number;
  field: FieldName;
  op: Op;
  value: string;
}

type Combinator = 'all' | 'any';
type Mode = 'builder' | 'json';

interface Leaf {
  field: string;
  op: string;
  value?: unknown;
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isLeaf(value: unknown): value is Leaf {
  return isObject(value) && typeof value.field === 'string' && typeof value.op === 'string';
}

function isFieldName(value: string): value is FieldName {
  return value in FIELDS;
}

let nextKey = 1;

function leafToCondition(leaf: Leaf): Condition | null {
  if (!isFieldName(leaf.field)) return null;
  const op = leaf.op as Op;
  if (!FIELDS[leaf.field].ops.includes(op)) return null;
  const value = Array.isArray(leaf.value) ? leaf.value.map(String).join(', ') : leaf.value === undefined ? '' : String(leaf.value);
  return { key: nextKey++, field: leaf.field, op, value };
}

/** A tree the builder can show: one leaf, or all/any over leaves. Null when it is nested deeper. */
function toBuilder(tree: unknown): { combinator: Combinator; conditions: Condition[] } | null {
  if (tree === null || tree === undefined) return { combinator: 'all', conditions: [] };
  if (isLeaf(tree)) {
    const condition = leafToCondition(tree);
    return condition ? { combinator: 'all', conditions: [condition] } : null;
  }
  if (!isObject(tree)) return null;
  const combinator: Combinator | null = Array.isArray(tree.all) ? 'all' : Array.isArray(tree.any) ? 'any' : null;
  if (!combinator) return null;
  const children = tree[combinator] as unknown[];
  const conditions: Condition[] = [];
  for (const child of children) {
    if (!isLeaf(child)) return null;
    const condition = leafToCondition(child);
    if (!condition) return null;
    conditions.push(condition);
  }
  return { combinator, conditions };
}

function conditionValue(condition: Condition): unknown {
  const kind = FIELDS[condition.field].kind;
  if (condition.op === 'exists') return true;
  const one = (text: string): unknown => {
    const trimmed = text.trim();
    if (kind === 'int') return /^-?\d+$/.test(trimmed) ? Number(trimmed) : trimmed;
    if (kind === 'bool') return trimmed === 'true';
    return trimmed;
  };
  if (condition.op === 'in' || condition.op === 'not_in') {
    return condition.value
      .split(',')
      .map((part) => part.trim())
      .filter((part) => part !== '')
      .map(one);
  }
  return one(condition.value);
}

function fromBuilder(combinator: Combinator, conditions: Condition[]): unknown {
  if (conditions.length === 0) return null;
  const leaves = conditions.map((condition) => ({ field: condition.field, op: condition.op, value: conditionValue(condition) }));
  return { [combinator]: leaves };
}

export interface RuleState {
  mode: Mode;
  combinator: Combinator;
  conditions: Condition[];
  json: string;
  /** The JSON could not be shown as conditions. */
  nested: boolean;
}

function blankCondition(): Condition {
  return { key: nextKey++, field: 'country', op: 'eq', value: '' };
}

/** Editor state for a stored rule tree, or for a new group when the tree is null. */
export function initialRuleState(tree: unknown): RuleState {
  const builder = toBuilder(tree);
  return {
    mode: builder ? 'builder' : 'json',
    combinator: builder?.combinator ?? 'all',
    conditions: builder && builder.conditions.length > 0 ? builder.conditions : [blankCondition()],
    json: JSON.stringify(tree ?? { all: [] }, null, 2),
    nested: false,
  };
}

/** The rule tree the editor shows, or why it cannot be sent. */
export function resolveRules(state: RuleState): { rules: unknown; error: 'invalidJson' | 'noConditions' | null } {
  if (state.mode === 'json') {
    try {
      return { rules: JSON.parse(state.json) as unknown, error: null };
    } catch {
      return { rules: null, error: 'invalidJson' };
    }
  }
  if (state.conditions.length === 0) return { rules: null, error: 'noConditions' };
  return { rules: fromBuilder(state.combinator, state.conditions), error: null };
}

export interface RuleEditorProps {
  value: RuleState;
  onChange: (next: RuleState) => void;
  /** Error of the server for the field "rules" or one of its parts. */
  errorMessage?: string | undefined;
}

/**
 * Editor of the rule tree of a dynamic group: a list of conditions joined by "all" or "any",
 * or the JSON of the tree for nested rules. The preview asks the server which nodes match.
 */
export function RuleEditor({ value, onChange, errorMessage }: RuleEditorProps) {
  const t = useT();
  const api = useApiClient();
  const { mode, combinator, conditions, json, nested } = value;
  const [preview, setPreview] = useState<{ key: string; data: NodeGroupPreview } | null>(null);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [previewing, setPreviewing] = useState(false);

  const resolved = resolveRules(value);
  const currentKey = JSON.stringify(resolved.rules);
  // A preview belongs to the rules it was asked for. After an edit it is no longer shown.
  const shown = preview && preview.key === currentKey ? preview.data : null;

  const set = (patch: Partial<RuleState>) => onChange({ ...value, ...patch });

  const switchMode = (next: Mode) => {
    if (next === mode) return;
    if (next === 'json') {
      set({ mode: 'json', nested: false, json: JSON.stringify(fromBuilder(combinator, conditions) ?? { all: [] }, null, 2) });
      return;
    }
    let parsed: unknown;
    try {
      parsed = JSON.parse(json);
    } catch {
      set({ nested: true });
      return;
    }
    const builder = toBuilder(parsed);
    if (!builder) {
      set({ nested: true });
      return;
    }
    set({
      mode: 'builder',
      nested: false,
      combinator: builder.combinator,
      conditions: builder.conditions.length > 0 ? builder.conditions : [blankCondition()],
    });
  };

  const update = (key: number, patch: Partial<Condition>) => {
    set({
      conditions: conditions.map((condition) => {
        if (condition.key !== key) return condition;
        const next = { ...condition, ...patch };
        if (patch.field && !FIELDS[patch.field].ops.includes(next.op)) next.op = FIELDS[patch.field].ops[0] ?? 'eq';
        if (patch.field && FIELDS[patch.field].kind === 'bool') next.value = 'true';
        return next;
      }),
    });
  };

  const runPreview = async () => {
    if (resolved.error || resolved.rules === null) {
      setPreviewError(t(`opsNodes.rules.${resolved.error ?? 'noConditions'}`));
      return;
    }
    setPreviewing(true);
    setPreviewError(null);
    try {
      setPreview({ key: currentKey, data: (await api.admin.groups.preview(resolved.rules)).data });
    } catch (error) {
      setPreview(null);
      setPreviewError(toApiError(error).problem.detail ?? t('opsNodes.rules.previewFailed'));
    } finally {
      setPreviewing(false);
    }
  };

  return (
    <div className={local.rules}>
      <SegmentedControl<Mode>
        aria-label={t('opsNodes.rules.modeLabel')}
        size="sm"
        value={mode}
        onChange={switchMode}
        options={[
          { id: 'builder', label: t('opsNodes.rules.builder') },
          { id: 'json', label: t('opsNodes.rules.json') },
        ]}
      />
      {nested ? <Banner tone="info">{t('opsNodes.rules.nested')}</Banner> : null}
      {mode === 'builder' ? (
        <>
          <Select<Combinator>
            label={t('opsNodes.rules.match')}
            items={[
              { id: 'all', label: t('opsNodes.rules.all') },
              { id: 'any', label: t('opsNodes.rules.any') },
            ]}
            selectedKey={combinator}
            onSelectionChange={(next) => set({ combinator: next })}
          />
          <ol className={local.conditions}>
            {conditions.map((condition) => {
              const field = FIELDS[condition.field];
              const list = condition.op === 'in' || condition.op === 'not_in';
              return (
                <li key={condition.key} className={local.condition}>
                  <Select<FieldName>
                    aria-label={t('opsNodes.rules.field')}
                    items={FIELD_NAMES.map((name) => ({ id: name, label: t(`opsNodes.rules.fields.${name}`) }))}
                    selectedKey={condition.field}
                    onSelectionChange={(name) => update(condition.key, { field: name })}
                    fullWidth
                  />
                  <Select<Op>
                    aria-label={t('opsNodes.rules.op')}
                    items={field.ops.map((op) => ({ id: op, label: t(`opsNodes.rules.ops.${op}`) }))}
                    selectedKey={condition.op}
                    onSelectionChange={(op) => update(condition.key, { op })}
                    fullWidth
                  />
                  {condition.op === 'exists' ? (
                    <span />
                  ) : field.kind === 'bool' ? (
                    <Select<'true' | 'false'>
                      aria-label={t('opsNodes.rules.value')}
                      items={[
                        { id: 'true', label: t('opsNodes.rules.true') },
                        { id: 'false', label: t('opsNodes.rules.false') },
                      ]}
                      selectedKey={condition.value === 'false' ? 'false' : 'true'}
                      onSelectionChange={(value) => update(condition.key, { value })}
                      fullWidth
                    />
                  ) : (
                    <Input
                      aria-label={list ? t('opsNodes.rules.valueList') : t('opsNodes.rules.value')}
                      placeholder={list ? t('opsNodes.rules.valueList') : t('opsNodes.rules.value')}
                      value={condition.value}
                      onChange={(value) => update(condition.key, { value })}
                      mono
                      description={field.values ? t('opsNodes.rules.allowed', { values: field.values.join(', ') }) : undefined}
                    />
                  )}
                  <IconButton
                    label={t('opsNodes.rules.removeCondition')}
                    onPress={() => set({ conditions: conditions.filter((item) => item.key !== condition.key) })}
                    isDisabled={conditions.length === 1}
                  >
                    <Trash2 />
                  </IconButton>
                </li>
              );
            })}
          </ol>
          <div>
            <Button
              size="sm"
              variant="ghost"
              iconStart={<Plus />}
              onPress={() => set({ conditions: [...conditions, blankCondition()] })}
            >
              {t('opsNodes.rules.addCondition')}
            </Button>
          </div>
        </>
      ) : (
        <Textarea
          label={t('opsNodes.groups.rulesJson')}
          value={json}
          onChange={(next) => set({ json: next })}
          rows={10}
          mono
        />
      )}
      {errorMessage ? <Banner tone="crit">{errorMessage}</Banner> : null}
      <div className={styles.actions}>
        <Button size="sm" loading={previewing} onPress={() => void runPreview()}>
          {t('opsNodes.rules.preview')}
        </Button>
        {shown ? <span>{t('opsNodes.rules.previewText', { count: shown.count })}</span> : null}
        {previewError ? <span className={local.error}>{previewError}</span> : null}
      </div>
      {shown && shown.sample.length > 0 ? (
        <div className={local.sample}>
          <span className={styles.quiet}>{t('opsNodes.rules.previewSample')}</span>
          <span className={styles.tags}>
            {shown.sample.slice(0, 12).map((node) => (
              <Tag key={node.id} size="sm" mono>
                {node.name}
              </Tag>
            ))}
          </span>
        </div>
      ) : null}
    </div>
  );
}

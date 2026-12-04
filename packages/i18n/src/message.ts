import type { Locale } from './locale';

/**
 * ICU-light message format.
 *
 *   "Hello {name}"
 *   "{count, plural, =0 {No nodes} one {# node} other {# nodes}}"
 *   "{value, number}"
 *   "{kind, select, probe {Probe} anchor {Anchor} other {Node}}"
 *
 * Plural categories come from Intl.PluralRules of the active locale. "#" inside a plural branch is
 * the number, formatted for the locale. Branches may nest.
 */

export type MessageValue = string | number | null | undefined;
export type MessageParams = Record<string, MessageValue>;

type Node =
  | { kind: 'text'; value: string }
  | { kind: 'arg'; name: string }
  | { kind: 'number'; name: string }
  | { kind: 'plural'; name: string; branches: Record<string, Node[]> }
  | { kind: 'select'; name: string; branches: Record<string, Node[]> }
  | { kind: 'pound' };

const cache = new Map<string, Node[]>();
const pluralRules = new Map<string, Intl.PluralRules>();
const numberFormats = new Map<string, Intl.NumberFormat>();

function parse(template: string): Node[] {
  const cached = cache.get(template);
  if (cached) return cached;
  let pos = 0;

  function parseNodes(inPlural: boolean, untilBrace: boolean): Node[] {
    const nodes: Node[] = [];
    let text = '';
    const flush = () => {
      if (text) nodes.push({ kind: 'text', value: text });
      text = '';
    };
    while (pos < template.length) {
      const ch = template[pos];
      if (ch === '}' && untilBrace) break;
      if (ch === '#' && inPlural) {
        flush();
        nodes.push({ kind: 'pound' });
        pos += 1;
      } else if (ch === '{') {
        flush();
        pos += 1;
        nodes.push(parseArgument());
      } else {
        text += ch;
        pos += 1;
      }
    }
    flush();
    return nodes;
  }

  function readUntil(stop: RegExp): string {
    const start = pos;
    while (pos < template.length && !stop.test(template[pos] ?? '')) pos += 1;
    return template.slice(start, pos).trim();
  }

  function skipSpace() {
    while (pos < template.length && /\s/.test(template[pos] ?? '')) pos += 1;
  }

  function parseArgument(): Node {
    const name = readUntil(/[,}]/);
    if (template[pos] === '}') {
      pos += 1;
      return { kind: 'arg', name };
    }
    pos += 1; // ","
    const type = readUntil(/[,}]/);
    if (template[pos] === '}') {
      pos += 1;
      return type === 'number' ? { kind: 'number', name } : { kind: 'arg', name };
    }
    pos += 1; // ","
    const branches: Record<string, Node[]> = {};
    for (;;) {
      skipSpace();
      if (pos >= template.length || template[pos] === '}') break;
      const selector = readUntil(/[{}]/);
      if (template[pos] !== '{') break;
      pos += 1;
      branches[selector] = parseNodes(type === 'plural', true);
      pos += 1; // "}"
    }
    pos += 1; // closing "}" of the argument
    return type === 'plural' ? { kind: 'plural', name, branches } : { kind: 'select', name, branches };
  }

  const nodes = parseNodes(false, false);
  cache.set(template, nodes);
  return nodes;
}

function formatNumber(locale: Locale, value: number): string {
  let fmt = numberFormats.get(locale);
  if (!fmt) {
    fmt = new Intl.NumberFormat(locale);
    numberFormats.set(locale, fmt);
  }
  return fmt.format(value);
}

function pluralCategory(locale: Locale, value: number): Intl.LDMLPluralRule {
  let rules = pluralRules.get(locale);
  if (!rules) {
    rules = new Intl.PluralRules(locale);
    pluralRules.set(locale, rules);
  }
  return rules.select(value);
}

function render(nodes: Node[], params: MessageParams, locale: Locale, pound: number | null): string {
  let out = '';
  for (const node of nodes) {
    switch (node.kind) {
      case 'text':
        out += node.value;
        break;
      case 'pound':
        out += pound === null ? '#' : formatNumber(locale, pound);
        break;
      case 'arg': {
        const value = params[node.name];
        out += value === undefined || value === null ? `{${node.name}}` : String(value);
        break;
      }
      case 'number': {
        const value = params[node.name];
        out += typeof value === 'number' ? formatNumber(locale, value) : `{${node.name}}`;
        break;
      }
      case 'plural': {
        const raw = params[node.name];
        const value = typeof raw === 'number' ? raw : Number(raw);
        if (!Number.isFinite(value)) {
          out += `{${node.name}}`;
          break;
        }
        const branch =
          node.branches[`=${value}`] ??
          node.branches[pluralCategory(locale, value)] ??
          node.branches.other ??
          [];
        out += render(branch, params, locale, value);
        break;
      }
      case 'select': {
        const value = params[node.name];
        const branch = node.branches[String(value)] ?? node.branches.other ?? [];
        out += render(branch, params, locale, pound);
        break;
      }
    }
  }
  return out;
}

/** Formats one message template. A missing parameter stays visible as "{name}". */
export function formatMessage(template: string, params: MessageParams | undefined, locale: Locale): string {
  if (!template.includes('{')) return template;
  return render(parse(template), params ?? {}, locale, null);
}

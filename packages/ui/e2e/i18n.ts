/**
 * Checks of the visible text of a page against the dictionaries: English strings on a German page,
 * raw message keys, and values that leaked from code ("undefined", "NaN", "null").
 */

type Tree = { readonly [key: string]: string | Tree };

function flatten(tree: Tree, prefix = '', out = new Map<string, string>()): Map<string, string> {
  for (const [key, value] of Object.entries(tree)) {
    const path = prefix ? `${prefix}.${key}` : key;
    if (typeof value === 'string') out.set(path, value);
    else flatten(value, path, out);
  }
  return out;
}

/** The literal text runs of a message, without arguments, plural and select syntax. */
export function literalRuns(message: string): string[] {
  return message
    .replace(/\{\s*\w+\s*(?:,\s*number\s*)?\}/g, '\0')
    .replace(/\{\s*\w+\s*,\s*(?:plural|select)\s*,/g, '\0')
    .replace(/[=\w-]+\s*\{/g, '\0')
    .replace(/[{}#]/g, '\0')
    .split('\0')
    .map((run) => run.replace(/\s+/g, ' ').trim())
    .filter((run) => run !== '');
}

const MIN_LENGTH = 12;

/**
 * English text runs that cannot appear on a German page: they come from an English message whose
 * German version differs, they have at least two words, and no German message contains them.
 */
export function englishOnlyRuns(en: Tree, de: Tree): string[] {
  const english = flatten(en);
  const german = flatten(de);
  const germanText = Array.from(german.values()).join('\n').toLowerCase();
  const runs = new Set<string>();
  for (const [key, value] of english) {
    if (german.get(key) === value) continue;
    for (const run of literalRuns(value)) {
      if (run.length < MIN_LENGTH || !run.includes(' ') || !/[a-z]/i.test(run)) continue;
      if (germanText.includes(run.toLowerCase())) continue;
      runs.add(run);
    }
  }
  return Array.from(runs);
}

/** Every message key of a dictionary ("account.profile.title"). */
export function messageKeys(tree: Tree): Set<string> {
  return new Set(flatten(tree).keys());
}

export interface TextFindings {
  english: string[];
  rawKeys: string[];
  leakedValues: string[];
}

const LEAKED = /\b(?:undefined|NaN|null)\b|\[object Object\]|Invalid Date/g;

/** Finds English runs, raw keys and leaked values in a visible text. */
export function inspectText(
  text: string,
  options: {
    englishRuns?: readonly string[];
    keys: ReadonlySet<string>;
    allow?: readonly RegExp[];
    /** English runs that are right where they stand (for example sentences of the API). */
    allowRuns?: ReadonlySet<string>;
  },
): TextFindings {
  const allowed = (found: string) => (options.allow ?? []).some((pattern) => pattern.test(found));
  const english = (options.englishRuns ?? []).filter(
    (run) => text.includes(run) && !allowed(run) && !options.allowRuns?.has(run),
  );
  const rawKeys = Array.from(text.matchAll(/\b[a-zA-Z]+(?:\.[a-zA-Z0-9_]+)+\b/g))
    .map((match) => match[0])
    .filter((token) => options.keys.has(token) && !allowed(token));
  const leakedValues = Array.from(text.matchAll(LEAKED))
    .map((match) => {
      const start = Math.max(0, match.index - 30);
      return text.slice(start, match.index + match[0].length + 30).replace(/\s+/g, ' ');
    })
    .filter((context) => !allowed(context));
  return { english, rawKeys: Array.from(new Set(rawKeys)), leakedValues };
}

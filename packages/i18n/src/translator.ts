import type { Locale } from './locale';
import { formatMessage, type MessageParams } from './message';

/** A dictionary: nested objects of message templates. */
export interface MessageTree {
  [key: string]: string | MessageTree;
}

/**
 * Widens a dictionary to its shape: same keys, every leaf a string. German dictionaries are
 * declared as `Shape<typeof en>`, so a missing or misspelled key does not compile.
 */
export type Shape<T> = {
  [K in keyof T]: T[K] extends string ? string : Shape<T[K]>;
};

/** Dotted paths of all leaves, e.g. "state.observed.operational". */
export type MessageKey<T> = {
  [K in keyof T & string]: T[K] extends string ? K : `${K}.${MessageKey<T[K]>}`;
}[keyof T & string];

export interface Translator<T> {
  (key: MessageKey<T>, params?: MessageParams): string;
  locale: Locale;
  /** For keys built at run time (for example a state name from the API). Returns the fallback, or the key. */
  dynamic: (key: string, params?: MessageParams, fallback?: string) => string;
  has: (key: string) => boolean;
}

function lookup(tree: unknown, key: string): string | undefined {
  let node: unknown = tree;
  for (const part of key.split('.')) {
    if (typeof node !== 'object' || node === null) return undefined;
    node = (node as Record<string, unknown>)[part];
  }
  return typeof node === 'string' ? node : undefined;
}

export function createTranslator<T>(locale: Locale, messages: T): Translator<T> {
  const dynamic = (key: string, params?: MessageParams, fallback?: string): string => {
    const template = lookup(messages, key);
    if (template === undefined) return fallback ?? key;
    return formatMessage(template, params, locale);
  };
  return Object.assign((key: MessageKey<T>, params?: MessageParams) => dynamic(key, params), {
    locale,
    dynamic,
    has: (key: string) => lookup(messages, key) !== undefined,
  });
}

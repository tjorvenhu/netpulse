'use client';

import {
  createContext,
  useContext,
  useId,
  useSyncExternalStore,
  type ComponentType,
  type ReactNode,
} from 'react';

import { useRouter } from 'next/navigation';

import { writeLocaleCookie, type Locale } from '@netpulse/i18n';
import { cx, readToken } from '@netpulse/ui';

import styles from './reference.module.css';

/** Where an example is imported from. Shown next to its name. */
export type Entry = 'ui' | 'charts' | 'css';

export const ENTRY_LABEL: Record<Entry, string> = {
  ui: '@netpulse/ui',
  charts: '@netpulse/ui/charts',
  css: '@netpulse/ui/styles.css',
};

export interface ExampleDef {
  /**
   * The export name. Unique on the page: it is the heading, the anchor and the accessible name
   * of the region.
   */
  name: string;
  entry?: Entry;
  /** Renders the states. Left out when the live example sits elsewhere on the page (`target`). */
  Component?: ComponentType;
  /** Id of the element that is the live example, for components the page itself is built from. */
  target?: string;
}

export interface SectionDef {
  id: string;
  title: string;
  examples: ExampleDef[];
}

export function exampleId(name: string): string {
  return `c-${name.replace(/[^A-Za-z0-9]+/g, '-').toLowerCase()}`;
}

type Layout = 'row' | 'rowStart' | 'stack' | 'block' | 'scroll' | 'columns';

/**
 * One state of a component: the prop that produces it as a label, the rendering next to it.
 * A labelled group, so the label is also what assistive technology announces.
 */
export function Variant({
  label,
  layout = 'row',
  children,
}: {
  label: string;
  layout?: Layout;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <div className={styles.variant} role="group" aria-labelledby={id}>
      <div className={cx('np-mono', styles.variantLabel)} id={id}>
        {label}
      </div>
      <div className={styles[layout]}>{children}</div>
    </div>
  );
}

/** A rendering with its value written under it, for marks that carry no word of their own. */
export function Sample({ caption, children }: { caption: string; children: ReactNode }) {
  return (
    <span className={styles.sample}>
      <span className={styles.sampleBody}>{children}</span>
      <span className={cx('np-mono', styles.sampleCaption)}>{caption}</span>
    </span>
  );
}

/** A frame with a fixed size, for components that fill their container (Sidebar, TopBar). */
export function Frame({ tall, children }: { tall?: boolean; children: ReactNode }) {
  return <div className={cx(styles.frame, tall && styles.frameTall)}>{children}</div>;
}

/** The configured brand name (NETPULSE_BRAND_NAME), passed down from the server page. */
export const BrandContext = createContext('');

export function useBrandName(): string {
  return useContext(BrandContext);
}

/** Stores the chosen locale and renders the route again, the way the shell of an app does it. */
export function useChangeLocale(): (locale: Locale) => void {
  const router = useRouter();
  return (locale) => {
    writeLocaleCookie(locale);
    router.refresh();
  };
}

const subscribeNever = () => () => {};

/** The computed value of a token. Empty on the server and before hydration. */
export function useTokenValue(name: `--np-${string}`): string {
  return useSyncExternalStore(
    subscribeNever,
    () => readToken(name),
    () => '',
  );
}

let loadedAt: number | null = null;
const readLoadedAt = () => (loadedAt ??= Date.now());

/**
 * The time at which the page loaded in the browser, null on the server. Relative times in the
 * examples are measured from it, so "3 minutes ago" stays "3 minutes ago" on every visit.
 */
export function useLoadedAt(): number | null {
  return useSyncExternalStore(subscribeNever, readLoadedAt, () => null);
}

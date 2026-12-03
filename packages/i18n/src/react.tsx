'use client';

import { createContext, useContext, useMemo, type ReactNode } from 'react';

import { createFormatters, type Formatters } from './format';
import { DEFAULT_LOCALE, type Locale } from './locale';
import { sharedMessages, type SharedMessages } from './messages';
import { createTranslator, type Translator } from './translator';

interface I18nContextValue {
  locale: Locale;
}

const I18nContext = createContext<I18nContextValue>({ locale: DEFAULT_LOCALE });

export interface I18nProviderProps {
  locale: Locale;
  children: ReactNode;
}

/** Makes the active locale available to client components. Set once in the root layout. */
export function I18nProvider({ locale, children }: I18nProviderProps) {
  const value = useMemo(() => ({ locale }), [locale]);
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useLocale(): Locale {
  return useContext(I18nContext).locale;
}

/** Number, date and relative time formatting for the active locale. */
export function useFormatters(): Formatters {
  const locale = useLocale();
  return useMemo(() => createFormatters(locale), [locale]);
}

/** Translator over the shared namespaces (common, state, ui, controls, table, charts). */
export function useSharedT(): Translator<SharedMessages> {
  const locale = useLocale();
  return useMemo(() => createTranslator(locale, sharedMessages[locale]), [locale]);
}

/**
 * Builds the typed `useT` hook of an app from its dictionaries:
 *
 *   export const useT = createUseT(dictionaries);
 */
export function createUseT<T>(dictionaries: Record<Locale, T>): () => Translator<T> {
  return function useT() {
    const locale = useLocale();
    return useMemo(() => createTranslator(locale, dictionaries[locale]), [locale]);
  };
}

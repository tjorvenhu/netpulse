import 'server-only';

import { cache } from 'react';
import { cookies, headers } from 'next/headers';

import {
  createFormatters,
  createTranslator,
  LOCALE_COOKIE,
  resolveLocale,
  type Locale,
} from '@netpulse/i18n';

import { dictionaries } from './dictionaries';

/** Locale of the request: cookie np_locale, then Accept-Language, then NETPULSE_DEFAULT_LOCALE. */
export const getLocale = cache(async (): Promise<Locale> => {
  const [cookieStore, requestHeaders] = await Promise.all([cookies(), headers()]);
  return resolveLocale({
    cookie: cookieStore.get(LOCALE_COOKIE)?.value,
    acceptLanguage: requestHeaders.get('accept-language'),
    fallback: process.env.NETPULSE_DEFAULT_LOCALE,
  });
});

/**
 * Translator and formatters for server components:
 *
 *   const { t, fmt } = await getI18n();
 */
export const getI18n = cache(async () => {
  const locale = await getLocale();
  return {
    locale,
    t: createTranslator(locale, dictionaries[locale]),
    fmt: createFormatters(locale),
  };
});

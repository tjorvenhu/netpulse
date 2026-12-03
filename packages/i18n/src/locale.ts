export const LOCALES = ['en', 'de'] as const;
export type Locale = (typeof LOCALES)[number];

export const DEFAULT_LOCALE: Locale = 'en';
export const LOCALE_COOKIE = 'np_locale';

/** Names of the locales in their own language, for the locale switch. */
export const LOCALE_NAMES: Record<Locale, string> = {
  en: 'English',
  de: 'Deutsch',
};

export function isLocale(value: unknown): value is Locale {
  return typeof value === 'string' && (LOCALES as readonly string[]).includes(value);
}

/** Picks the best supported locale from an Accept-Language header, or null. */
export function matchAcceptLanguage(header: string | null | undefined): Locale | null {
  if (!header) return null;
  const ranked = header
    .split(',')
    .map((part) => {
      const [tag = '', ...params] = part.trim().split(';');
      const qParam = params.find((p) => p.trim().startsWith('q='));
      const q = qParam ? Number.parseFloat(qParam.trim().slice(2)) : 1;
      return { tag: tag.trim().toLowerCase(), q: Number.isFinite(q) ? q : 0 };
    })
    .filter((entry) => entry.tag !== '' && entry.q > 0)
    .sort((a, b) => b.q - a.q);

  for (const { tag } of ranked) {
    const base = tag.split('-')[0];
    if (isLocale(tag)) return tag;
    if (isLocale(base)) return base;
  }
  return null;
}

export interface LocaleSources {
  /** Value of the np_locale cookie. */
  cookie?: string | null | undefined;
  /** Value of the Accept-Language request header. */
  acceptLanguage?: string | null | undefined;
  /** NETPULSE_DEFAULT_LOCALE. */
  fallback?: string | null | undefined;
}

/** Resolution order: cookie, Accept-Language, configured default, "en". */
export function resolveLocale(sources: LocaleSources): Locale {
  if (isLocale(sources.cookie)) return sources.cookie;
  const accepted = matchAcceptLanguage(sources.acceptLanguage);
  if (accepted) return accepted;
  if (isLocale(sources.fallback)) return sources.fallback;
  return DEFAULT_LOCALE;
}

/** Stores the chosen locale for one year. Browser only. */
export function writeLocaleCookie(locale: Locale): void {
  if (typeof document === 'undefined') return;
  const secure = window.location.protocol === 'https:' ? '; Secure' : '';
  document.cookie = `${LOCALE_COOKIE}=${locale}; Path=/; Max-Age=31536000; SameSite=Lax${secure}`;
}

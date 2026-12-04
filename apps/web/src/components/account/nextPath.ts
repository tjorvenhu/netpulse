/**
 * The page to return to after signing in, from a `?next=` parameter. Only paths of this site
 * are accepted, so the parameter cannot send a visitor to another origin.
 */
export function safeNextPath(
  value: string | string[] | undefined | null,
  fallback = '/account',
): string {
  const raw = Array.isArray(value) ? value[0] : value;
  if (!raw || !raw.startsWith('/') || raw.startsWith('//') || raw.includes('\\')) return fallback;
  for (let i = 0; i < raw.length; i += 1) if (raw.charCodeAt(i) < 0x20) return fallback;
  return raw;
}

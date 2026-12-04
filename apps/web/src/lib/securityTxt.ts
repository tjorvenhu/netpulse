/**
 * /.well-known/security.txt (RFC 9116), built from the configuration of the installation.
 *
 * The contact is a setting, never a constant of the project: without a valid
 * NETPULSE_SECURITY_CONTACT there is no file at all (the route answers 404).
 */

export interface SecurityTxtConfig {
  /** NETPULSE_SECURITY_CONTACT: e-mail addresses or mailto:, https: or tel: URIs, comma separated. */
  contact?: string | undefined;
  /** NETPULSE_SECURITY_POLICY_URL: https URL of the disclosure policy. Optional. */
  policyUrl?: string | undefined;
  /** NETPULSE_PUBLIC_URL: origin of the website, for the Canonical field. Optional. */
  publicUrl?: string | undefined;
  now: Date;
}

/** RFC 9116 recommends less than a year. The file is built per request, so it never runs out. */
export const SECURITY_TXT_VALID_DAYS = 90;

const EMAIL = /^[^\s@<>(),;:"[\]\\]+@[^\s@<>(),;:"[\]\\]+\.[^\s@<>(),;:"[\]\\]+$/;
const CONTACT_SCHEMES = new Set(['mailto:', 'https:', 'tel:']);

function parseUri(value: string, schemes: Set<string>): string | null {
  // URL parsing drops tabs and line breaks. A value with any whitespace is refused before, so
  // nothing can add a line to the file.
  if (value === '' || /\s/.test(value)) return null;
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return null;
  }
  if (!schemes.has(url.protocol)) return null;
  if (
    url.protocol === 'https:' &&
    (url.hostname === '' || url.username !== '' || url.password !== '')
  ) {
    return null;
  }
  if (url.protocol === 'mailto:' && !EMAIL.test(decodeURIComponent(url.pathname))) return null;
  return url.href;
}

/** The valid contact URIs of a NETPULSE_SECURITY_CONTACT value, in order, without repeats. */
export function parseContacts(raw: string | undefined): string[] {
  const out: string[] = [];
  for (const part of (raw ?? '').split(',')) {
    const value = part.trim();
    const uri = EMAIL.test(value)
      ? parseUri(`mailto:${value}`, CONTACT_SCHEMES)
      : parseUri(value, CONTACT_SCHEMES);
    if (uri !== null && !out.includes(uri)) out.push(uri);
  }
  return out;
}

/** The text of the file, or null when no valid contact is configured. */
export function buildSecurityTxt(config: SecurityTxtConfig): string | null {
  const contacts = parseContacts(config.contact);
  if (contacts.length === 0) return null;

  const day = Date.UTC(
    config.now.getUTCFullYear(),
    config.now.getUTCMonth(),
    config.now.getUTCDate(),
  );
  const expires = new Date(day + SECURITY_TXT_VALID_DAYS * 86_400_000)
    .toISOString()
    .replace('.000Z', 'Z');

  const lines = contacts.map((uri) => `Contact: ${uri}`);
  lines.push(`Expires: ${expires}`);
  const policy = parseUri((config.policyUrl ?? '').trim(), new Set(['https:']));
  if (policy !== null) lines.push(`Policy: ${policy}`);
  const site = parseUri((config.publicUrl ?? '').trim(), new Set(['https:']));
  if (site !== null) lines.push(`Canonical: ${new URL('/.well-known/security.txt', site).href}`);
  return `${lines.join('\n')}\n`;
}

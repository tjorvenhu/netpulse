import { afterEach, describe, expect, it, vi } from 'vitest';

import { GET } from '../app/.well-known/security.txt/route';
import { SECURITY_TXT_VALID_DAYS, buildSecurityTxt, parseContacts } from './securityTxt';

const NOW = new Date('2026-12-04T15:30:12.345Z');

function fields(text: string): [string, string][] {
  expect(text.endsWith('\n')).toBe(true);
  return text
    .trimEnd()
    .split('\n')
    .map((line) => {
      const i = line.indexOf(': ');
      return [line.slice(0, i), line.slice(i + 2)];
    });
}

describe('parseContacts', () => {
  const cases: { name: string; raw: string | undefined; want: string[] }[] = [
    { name: 'nothing configured', raw: undefined, want: [] },
    { name: 'empty', raw: ' , ', want: [] },
    {
      name: 'a plain address becomes mailto',
      raw: 'security@example.org',
      want: ['mailto:security@example.org'],
    },
    {
      name: 'mailto stays',
      raw: 'mailto:security@example.org',
      want: ['mailto:security@example.org'],
    },
    {
      name: 'https form',
      raw: 'https://example.org/security',
      want: ['https://example.org/security'],
    },
    { name: 'phone', raw: 'tel:+49-30-1234567', want: ['tel:+49-30-1234567'] },
    {
      name: 'several, in order, without repeats',
      raw: 'https://example.org/report, security@example.org,mailto:security@example.org',
      want: ['https://example.org/report', 'mailto:security@example.org'],
    },
    { name: 'plain http is refused', raw: 'http://example.org/security', want: [] },
    { name: 'javascript is refused', raw: 'javascript:alert(1)', want: [] },
    { name: 'no address', raw: 'security', want: [] },
    { name: 'mailto without a valid address', raw: 'mailto:nobody', want: [] },
    { name: 'credentials in the URL are refused', raw: 'https://user:pw@example.org/', want: [] },
    {
      name: 'a line break cannot add a field',
      raw: 'https://example.org/\nPolicy: https://evil.example',
      want: [],
    },
    { name: 'spaces inside are refused', raw: 'security @example.org', want: [] },
  ];
  it.each(cases)('$name', ({ raw, want }) => {
    expect(parseContacts(raw)).toEqual(want);
  });
});

describe('buildSecurityTxt', () => {
  it('has no file without a contact, whatever else is set', () => {
    expect(buildSecurityTxt({ now: NOW })).toBeNull();
    expect(
      buildSecurityTxt({
        contact: 'not an address',
        policyUrl: 'https://example.org/policy',
        publicUrl: 'https://example.org',
        now: NOW,
      }),
    ).toBeNull();
  });

  it('builds contact, expiry, policy and canonical URL', () => {
    const text = buildSecurityTxt({
      contact: 'security@example.org, https://example.org/report',
      policyUrl: 'https://example.org/security-policy',
      publicUrl: 'https://netpulse.example.org/',
      now: NOW,
    });
    expect(fields(text ?? '')).toEqual([
      ['Contact', 'mailto:security@example.org'],
      ['Contact', 'https://example.org/report'],
      ['Expires', '2027-03-04T00:00:00Z'],
      ['Policy', 'https://example.org/security-policy'],
      ['Canonical', 'https://netpulse.example.org/.well-known/security.txt'],
    ]);
  });

  it('expires less than a year ahead and stays the same during one day', () => {
    const a = buildSecurityTxt({
      contact: 'security@example.org',
      now: new Date('2026-12-04T00:00:00Z'),
    });
    const b = buildSecurityTxt({
      contact: 'security@example.org',
      now: new Date('2026-12-04T23:59:59Z'),
    });
    expect(a).toBe(b);
    const expires = Date.parse(fields(a ?? '').find(([k]) => k === 'Expires')?.[1] ?? '');
    expect(expires - Date.parse('2026-12-04T00:00:00Z')).toBe(SECURITY_TXT_VALID_DAYS * 86_400_000);
    expect(SECURITY_TXT_VALID_DAYS).toBeLessThan(365);
  });

  it('leaves out a policy or canonical URL that is not https', () => {
    const text = buildSecurityTxt({
      contact: 'security@example.org',
      policyUrl: 'http://example.org/policy',
      publicUrl: 'http://localhost:3000',
      now: NOW,
    });
    expect(fields(text ?? '').map(([k]) => k)).toEqual(['Contact', 'Expires']);
  });
});

describe('GET /.well-known/security.txt', () => {
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it('answers 404 without a configured contact', async () => {
    vi.stubEnv('NETPULSE_SECURITY_CONTACT', '');
    const res = GET();
    expect(res.status).toBe(404);
    expect(res.headers.get('Cache-Control')).toBe('no-store');
    expect(await res.text()).not.toContain('Contact');
  });

  it('serves the configured contact as text', async () => {
    vi.stubEnv('NETPULSE_SECURITY_CONTACT', 'security@example.org');
    vi.stubEnv('NETPULSE_SECURITY_POLICY_URL', 'https://example.org/policy');
    vi.stubEnv('NETPULSE_PUBLIC_URL', 'https://netpulse.example.org');
    const res = GET();
    expect(res.status).toBe(200);
    expect(res.headers.get('Content-Type')).toBe('text/plain; charset=utf-8');
    const text = await res.text();
    expect(text).toContain('Contact: mailto:security@example.org\n');
    expect(text).toContain('Policy: https://example.org/policy\n');
    expect(text).toMatch(/^Expires: \d{4}-\d{2}-\d{2}T00:00:00Z$/m);
  });
});

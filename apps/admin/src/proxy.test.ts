import { STATIC_SECURITY_HEADERS } from '@netpulse/api-client/security';
import { NextRequest } from 'next/server';
import { afterEach, describe, expect, it, vi } from 'vitest';

import nextConfig from '../next.config';
import { proxy } from './proxy';

function csp(res: Response): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const part of (res.headers.get('Content-Security-Policy') ?? '').split('; ')) {
    const [name = '', ...values] = part.split(' ');
    out.set(name, values);
  }
  return out;
}

describe('proxy', () => {
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it('sends a policy with a fresh nonce, no indexing and no shared caching on every page', () => {
    const a = proxy(new NextRequest('https://admin.netpulse.example.org/'));
    const b = proxy(new NextRequest('https://admin.netpulse.example.org/nodes'));
    const nonceA = a.headers.get('x-middleware-request-x-nonce');
    expect(nonceA).toBeTruthy();
    expect(nonceA).not.toBe(b.headers.get('x-middleware-request-x-nonce'));
    expect(csp(a).get('script-src')).toContain(`'nonce-${nonceA}'`);
    expect(csp(a).get('frame-ancestors')).toEqual(["'none'"]);
    expect(csp(a).get('form-action')).toEqual(["'self'"]);
    expect(a.headers.get('X-Robots-Tag')).toBe('noindex, nofollow');
    expect(a.headers.get('Cache-Control')).toBe('private, no-store');
  });

  it('asks for https sub-resources only on an https operations center', () => {
    vi.stubEnv('NETPULSE_ADMIN_URL', 'https://admin.netpulse.example.org');
    expect(
      csp(proxy(new NextRequest('https://admin.netpulse.example.org/'))).has(
        'upgrade-insecure-requests',
      ),
    ).toBe(true);
    vi.stubEnv('NETPULSE_ADMIN_URL', 'http://localhost:3001');
    expect(
      csp(proxy(new NextRequest('http://localhost:3001/'))).has('upgrade-insecure-requests'),
    ).toBe(false);
  });

  it('passes /api on to the server', () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', 'http://server:8080');
    const res = proxy(new NextRequest('https://admin.netpulse.example.org/api/admin/v1/me'));
    expect(res.headers.get('x-middleware-rewrite')).toBe('http://server:8080/api/admin/v1/me');
  });
});

describe('next.config headers', () => {
  it('sends the static security headers on every path, and no HSTS (the proxy sets it)', async () => {
    const rules = (await nextConfig.headers?.()) ?? [];
    const all = rules.find((r) => r.source === '/:path*');
    expect(Object.fromEntries((all?.headers ?? []).map((h) => [h.key, h.value]))).toMatchObject(
      STATIC_SECURITY_HEADERS,
    );
    for (const rule of rules) {
      expect(rule.headers.map((h) => h.key.toLowerCase())).not.toContain(
        'strict-transport-security',
      );
    }
    expect(nextConfig.poweredByHeader).toBe(false);
  });
});

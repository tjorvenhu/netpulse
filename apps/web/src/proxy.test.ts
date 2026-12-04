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

  it('sends a policy with a fresh nonce on every page', () => {
    const a = proxy(new NextRequest('https://netpulse.example.org/'));
    const b = proxy(new NextRequest('https://netpulse.example.org/incidents'));
    const nonceA = a.headers.get('x-middleware-request-x-nonce');
    const nonceB = b.headers.get('x-middleware-request-x-nonce');
    expect(nonceA).toBeTruthy();
    expect(nonceA).not.toBe(nonceB);
    expect(csp(a).get('script-src')).toContain(`'nonce-${nonceA}'`);
    expect(csp(a).get('frame-ancestors')).toEqual(["'none'"]);
    expect(csp(a).get('object-src')).toEqual(["'none'"]);
    expect(csp(a).get('script-src')).not.toContain("'unsafe-inline'");
  });

  it('asks for https sub-resources only on an https site', () => {
    vi.stubEnv('NETPULSE_PUBLIC_URL', 'https://netpulse.example.org');
    expect(
      csp(proxy(new NextRequest('https://netpulse.example.org/'))).has('upgrade-insecure-requests'),
    ).toBe(true);
    vi.stubEnv('NETPULSE_PUBLIC_URL', 'http://localhost:3000');
    expect(
      csp(proxy(new NextRequest('http://localhost:3000/'))).has('upgrade-insecure-requests'),
    ).toBe(false);
  });

  it('passes /api on to the server without a page policy', () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', 'http://server:8080/');
    const res = proxy(new NextRequest('https://netpulse.example.org/api/v1/status?x=1'));
    expect(res.headers.get('x-middleware-rewrite')).toBe('http://server:8080/api/v1/status?x=1');
    expect(res.headers.get('Content-Security-Policy')).toBeNull();
  });
});

describe('next.config headers', () => {
  it('sends the static security headers on every path, and no HSTS (the proxy sets it)', async () => {
    const rules = (await nextConfig.headers?.()) ?? [];
    const all = rules.find((r) => r.source === '/:path*');
    expect(Object.fromEntries((all?.headers ?? []).map((h) => [h.key, h.value]))).toEqual(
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

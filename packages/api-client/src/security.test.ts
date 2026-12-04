import { describe, expect, it } from 'vitest';

import { buildCsp, createNonce, STATIC_SECURITY_HEADERS, type CspOptions } from './security';

const NONCE = 'dGVzdC1ub25jZS0xMjM0NQ==';

/** Splits a policy into its directives: name → values. */
function parseCsp(policy: string): Map<string, string[]> {
  const directives = new Map<string, string[]>();
  for (const part of policy.split('; ')) {
    const [name = '', ...values] = part.split(' ');
    expect(directives.has(name)).toBe(false);
    directives.set(name, values);
  }
  return directives;
}

function directive(options: CspOptions, name: string): string[] {
  const values = parseCsp(buildCsp(options)).get(name);
  if (!values) throw new Error(`the policy has no ${name}`);
  return values;
}

describe('buildCsp', () => {
  it('builds the strict production policy', () => {
    expect(Object.fromEntries(parseCsp(buildCsp({ nonce: NONCE })))).toEqual({
      'default-src': ["'self'"],
      'script-src': ["'self'", `'nonce-${NONCE}'`, "'strict-dynamic'"],
      'style-src': ["'self'", `'nonce-${NONCE}'`],
      'style-src-attr': ["'unsafe-inline'"],
      'img-src': ["'self'", 'data:', 'blob:'],
      'font-src': ["'self'"],
      'connect-src': ["'self'"],
      'worker-src': ["'self'", 'blob:'],
      'manifest-src': ["'self'"],
      'object-src': ["'none'"],
      'base-uri': ["'self'"],
      'form-action': ["'self'"],
      'frame-ancestors': ["'none'"],
    });
  });

  it('puts the nonce of the request into script-src', () => {
    expect(directive({ nonce: 'abc123' }, 'script-src')).toContain("'nonce-abc123'");
    expect(directive({ nonce: 'xyz789' }, 'script-src')).toContain("'nonce-xyz789'");
    expect(buildCsp({ nonce: 'xyz789' })).not.toContain('abc123');
  });

  it.each([{ dev: false }, { dev: true }, { dev: undefined }])(
    "always forbids framing and plugins (dev = $dev)",
    ({ dev }) => {
      const options: CspOptions = dev === undefined ? { nonce: NONCE } : { nonce: NONCE, dev };
      expect(directive(options, 'frame-ancestors')).toEqual(["'none'"]);
      expect(directive(options, 'object-src')).toEqual(["'none'"]);
      expect(directive(options, 'base-uri')).toEqual(["'self'"]);
      expect(directive(options, 'form-action')).toEqual(["'self'"]);
    },
  );

  it('allows no eval and no inline script or style element in production', () => {
    const policy = buildCsp({ nonce: NONCE });
    expect(policy).not.toContain("'unsafe-eval'");
    expect(directive({ nonce: NONCE }, 'script-src')).not.toContain("'unsafe-inline'");
    expect(directive({ nonce: NONCE }, 'style-src')).not.toContain("'unsafe-inline'");
    expect(directive({ nonce: NONCE }, 'connect-src')).toEqual(["'self'"]);
  });

  it('allows eval, inline styles and a websocket in development only', () => {
    const options = { nonce: NONCE, dev: true };
    expect(directive(options, 'script-src')).toEqual([
      "'self'",
      `'nonce-${NONCE}'`,
      "'strict-dynamic'",
      "'unsafe-eval'",
    ]);
    // A nonce next to 'unsafe-inline' would switch 'unsafe-inline' off.
    expect(directive(options, 'style-src')).toEqual(["'self'", "'unsafe-inline'"]);
    expect(directive(options, 'connect-src')).toEqual(["'self'", 'ws:', 'wss:']);
  });

  it('adds connect-src origins', () => {
    const connectSrc = ['https://tiles.example.org', 'https://imagery.example.org'];
    expect(directive({ nonce: NONCE, connectSrc }, 'connect-src')).toEqual(["'self'", ...connectSrc]);
    expect(directive({ nonce: NONCE, connectSrc, dev: true }, 'connect-src')).toEqual([
      "'self'",
      'ws:',
      'wss:',
      ...connectSrc,
    ]);
  });

  it('adds connect-src origins to connect-src only', () => {
    const policy = parseCsp(buildCsp({ nonce: NONCE, connectSrc: ['https://tiles.example.org'] }));
    for (const [name, values] of policy) {
      if (name !== 'connect-src') expect(values).not.toContain('https://tiles.example.org');
    }
  });

  it('adds img-src origins', () => {
    expect(directive({ nonce: NONCE, imgSrc: ['https://imagery.example.org'] }, 'img-src')).toEqual([
      "'self'",
      'data:',
      'blob:',
      'https://imagery.example.org',
    ]);
  });

  const upgrade: { name: string; value: boolean | undefined; expected: boolean }[] = [
    { name: 'when asked', value: true, expected: true },
    { name: 'not when switched off', value: false, expected: false },
    { name: 'not by default', value: undefined, expected: false },
  ];

  it.each(upgrade)('adds upgrade-insecure-requests $name', ({ value, expected }) => {
    const options: CspOptions = value === undefined ? { nonce: NONCE } : { nonce: NONCE, upgradeInsecureRequests: value };
    const policy = parseCsp(buildCsp(options));
    expect(policy.has('upgrade-insecure-requests')).toBe(expected);
    if (expected) expect(policy.get('upgrade-insecure-requests')).toEqual([]);
  });

  it('is one header line', () => {
    const policy = buildCsp({ nonce: NONCE, dev: true, connectSrc: ['https://a.example'], upgradeInsecureRequests: true });
    expect(policy).not.toMatch(/[\r\n]/);
    expect(policy.endsWith('; upgrade-insecure-requests')).toBe(true);
  });
});

describe('createNonce', () => {
  it('is 16 random bytes as base64', () => {
    const nonce = createNonce();
    expect(nonce).toMatch(/^[A-Za-z0-9+/]{22}==$/);
    expect(atob(nonce)).toHaveLength(16);
  });

  it('does not repeat', () => {
    const nonces = new Set(Array.from({ length: 1000 }, () => createNonce()));
    expect(nonces.size).toBe(1000);
  });

  it('fits into the policy as it is', () => {
    const nonce = createNonce();
    expect(directive({ nonce }, 'script-src')).toContain(`'nonce-${nonce}'`);
  });
});

describe('STATIC_SECURITY_HEADERS', () => {
  it('has the expected header names', () => {
    expect(Object.keys(STATIC_SECURITY_HEADERS).sort()).toEqual([
      'Cross-Origin-Opener-Policy',
      'Cross-Origin-Resource-Policy',
      'Permissions-Policy',
      'Referrer-Policy',
      'X-Content-Type-Options',
      'X-Frame-Options',
    ]);
  });

  it('forbids sniffing and framing', () => {
    expect(STATIC_SECURITY_HEADERS['X-Content-Type-Options']).toBe('nosniff');
    expect(STATIC_SECURITY_HEADERS['X-Frame-Options']).toBe('DENY');
    expect(STATIC_SECURITY_HEADERS['Referrer-Policy']).toBe('strict-origin-when-cross-origin');
    expect(STATIC_SECURITY_HEADERS['Cross-Origin-Opener-Policy']).toBe('same-origin');
    expect(STATIC_SECURITY_HEADERS['Cross-Origin-Resource-Policy']).toBe('same-origin');
  });

  it.each(['camera', 'microphone', 'geolocation', 'payment', 'usb', 'display-capture', 'hid', 'serial', 'midi'])(
    'switches the %s permission off',
    (feature) => {
      const policy = (STATIC_SECURITY_HEADERS['Permissions-Policy'] ?? '').split(', ');
      expect(policy).toContain(`${feature}=()`);
    },
  );

  it('leaves HSTS to the reverse proxy', () => {
    expect(Object.keys(STATIC_SECURITY_HEADERS).map((k) => k.toLowerCase())).not.toContain(
      'strict-transport-security',
    );
  });

  it('has only values that are valid in a header', () => {
    for (const value of Object.values(STATIC_SECURITY_HEADERS)) {
      expect(value).toMatch(/^[\x20-\x7e]+$/);
    }
  });
});

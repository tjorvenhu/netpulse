import { afterEach, describe, expect, it, vi } from 'vitest';

import { isDemoMode, readServerConfig, toPublicConfig, type ServerConfig } from './config';

afterEach(() => {
  vi.unstubAllEnvs();
  vi.resetModules();
});

describe('readServerConfig', () => {
  it('has a default for everything', () => {
    expect(readServerConfig({})).toEqual({
      brandName: 'NetPulse',
      publicUrl: 'http://localhost:3000',
      adminUrl: 'http://localhost:3001',
      apiUrl: 'http://localhost:8080',
      apiInternalUrl: 'http://127.0.0.1:8080',
      defaultLocale: 'en',
      demo: false,
    } satisfies ServerConfig);
  });

  it('reads every value from its variable', () => {
    expect(
      readServerConfig({
        NETPULSE_BRAND_NAME: 'Meshwatch',
        NETPULSE_PUBLIC_URL: 'https://meshwatch.example',
        NETPULSE_ADMIN_URL: 'https://ops.meshwatch.example',
        NETPULSE_API_URL: 'https://api.meshwatch.example',
        NETPULSE_API_INTERNAL_URL: 'http://server:8080',
        NETPULSE_DEFAULT_LOCALE: 'de',
        NEXT_PUBLIC_NETPULSE_DEMO: '1',
      }),
    ).toEqual({
      brandName: 'Meshwatch',
      publicUrl: 'https://meshwatch.example',
      adminUrl: 'https://ops.meshwatch.example',
      apiUrl: 'https://api.meshwatch.example',
      apiInternalUrl: 'http://server:8080',
      defaultLocale: 'de',
      demo: true,
    });
  });

  const blank: { name: string; value: string }[] = [
    { name: 'empty', value: '' },
    { name: 'only spaces', value: '   ' },
  ];

  it.each(blank)('falls back to the default when a variable is $name', ({ value }) => {
    const config = readServerConfig({
      NETPULSE_BRAND_NAME: value,
      NETPULSE_PUBLIC_URL: value,
      NETPULSE_ADMIN_URL: value,
      NETPULSE_API_URL: value,
      NETPULSE_API_INTERNAL_URL: value,
      NETPULSE_DEFAULT_LOCALE: value,
    });
    expect(config).toEqual(readServerConfig({}));
  });

  it('trims the values', () => {
    const config = readServerConfig({
      NETPULSE_BRAND_NAME: '  Meshwatch ',
      NETPULSE_API_INTERNAL_URL: ' http://server:8080 ',
      NETPULSE_DEFAULT_LOCALE: ' de ',
    });
    expect(config.brandName).toBe('Meshwatch');
    expect(config.apiInternalUrl).toBe('http://server:8080');
    expect(config.defaultLocale).toBe('de');
  });

  const urls: { value: string; expected: string }[] = [
    { value: 'https://netpulse.example/', expected: 'https://netpulse.example' },
    { value: 'https://netpulse.example///', expected: 'https://netpulse.example' },
    { value: 'https://netpulse.example/base/', expected: 'https://netpulse.example/base' },
    { value: 'https://netpulse.example', expected: 'https://netpulse.example' },
  ];

  it.each(urls)('removes trailing slashes from "$value"', ({ value, expected }) => {
    const config = readServerConfig({
      NETPULSE_PUBLIC_URL: value,
      NETPULSE_ADMIN_URL: value,
      NETPULSE_API_URL: value,
      NETPULSE_API_INTERNAL_URL: value,
    });
    expect(config.publicUrl).toBe(expected);
    expect(config.adminUrl).toBe(expected);
    expect(config.apiUrl).toBe(expected);
    expect(config.apiInternalUrl).toBe(expected);
  });

  const demo: { value: string | undefined; expected: boolean }[] = [
    { value: undefined, expected: false },
    { value: '', expected: false },
    { value: '0', expected: false },
    { value: 'true', expected: false },
    { value: 'yes', expected: false },
    { value: 'on', expected: false },
    { value: '1 ', expected: false },
    { value: ' 1', expected: false },
    { value: '01', expected: false },
    { value: '11', expected: false },
    { value: '1', expected: true },
  ];

  it.each(demo)('demo is $expected for NEXT_PUBLIC_NETPULSE_DEMO = "$value"', ({ value, expected }) => {
    expect(readServerConfig({ NEXT_PUBLIC_NETPULSE_DEMO: value }).demo).toBe(expected);
  });

  it('does not take the demo switch of the server (NETPULSE_DEMO_MODE) for its own', () => {
    expect(readServerConfig({ NETPULSE_DEMO_MODE: '1', NETPULSE_DEMO: '1' }).demo).toBe(false);
  });

  it('reads process.env when no environment is given', () => {
    vi.stubEnv('NETPULSE_BRAND_NAME', 'Meshwatch');
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', 'http://server:8080/');
    vi.stubEnv('NETPULSE_DEFAULT_LOCALE', undefined);

    const config = readServerConfig();
    expect(config.brandName).toBe('Meshwatch');
    expect(config.apiInternalUrl).toBe('http://server:8080');
    expect(config.defaultLocale).toBe('en');
    expect(config.demo).toBe(isDemoMode);
  });
});

describe('isDemoMode', () => {
  async function loadWith(value: string | undefined) {
    vi.resetModules();
    vi.stubEnv('NEXT_PUBLIC_NETPULSE_DEMO', value);
    return import('./config');
  }

  it('is off by default', async () => {
    const config = await loadWith(undefined);
    expect(config.isDemoMode).toBe(false);
    expect(config.readServerConfig().demo).toBe(false);
  });

  it.each(['', '0', 'true', '1 ', 'yes'])('stays off for "%s"', async (value) => {
    const config = await loadWith(value);
    expect(config.isDemoMode).toBe(false);
    expect(config.readServerConfig().demo).toBe(false);
  });

  it('is on for exactly "1"', async () => {
    const config = await loadWith('1');
    expect(config.isDemoMode).toBe(true);
    expect(config.readServerConfig().demo).toBe(true);
  });

  it('is fixed when the module loads: server and browser must agree', async () => {
    const config = await loadWith(undefined);
    vi.stubEnv('NEXT_PUBLIC_NETPULSE_DEMO', '1');
    expect(config.isDemoMode).toBe(false);
    expect(config.readServerConfig().demo).toBe(false);
  });
});

describe('toPublicConfig', () => {
  const server: ServerConfig = {
    brandName: 'Meshwatch',
    publicUrl: 'https://meshwatch.example',
    adminUrl: 'https://ops.meshwatch.example',
    apiUrl: 'https://api.meshwatch.example',
    apiInternalUrl: 'http://server:8080',
    defaultLocale: 'de',
    demo: false,
  };

  it('keeps what client components may see', () => {
    expect(toPublicConfig(server)).toEqual({
      brandName: 'Meshwatch',
      publicUrl: 'https://meshwatch.example',
      adminUrl: 'https://ops.meshwatch.example',
      apiUrl: 'https://api.meshwatch.example',
      demo: false,
    });
  });

  it('leaves the internal address of the API out', () => {
    const exposed = toPublicConfig(server);
    expect(exposed).not.toHaveProperty('apiInternalUrl');
    expect(JSON.stringify(exposed)).not.toContain('server:8080');
  });

  it('drops properties that are not part of the public configuration', () => {
    const exposed = toPublicConfig({ ...server, sessionSecret: 'do-not-leak' } as ServerConfig);
    expect(JSON.stringify(exposed)).not.toContain('do-not-leak');
  });
});

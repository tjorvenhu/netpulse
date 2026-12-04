/** Helpers for the tests of the demo provider: a fixed clock and a cookie jar in memory. */

import { createApiClient } from '../client';
import type { ApiRequest, Transport } from '../transport';
import type { Envelope } from '../types';
import { DEMO_ADMIN_COOKIE, DEMO_WEB_COOKIE, type DemoOptions } from './contract';
import { createDemoTransport } from './index';

export const TEST_NOW = Date.UTC(2026, 11, 4, 10, 30, 0);

export interface CookieJar {
  values: Map<string, string>;
  /** Every Set-Cookie string the provider wrote, in order. */
  written: string[];
  getCookie: () => string;
  setCookie: (cookie: string) => void;
}

export function createJar(initial: Record<string, string> = {}): CookieJar {
  const values = new Map(Object.entries(initial));
  const written: string[] = [];
  return {
    values,
    written,
    getCookie: () => [...values].map(([name, value]) => `${name}=${value}`).join('; '),
    setCookie: (cookie) => {
      written.push(cookie);
      const [pair = '', ...attributes] = cookie.split(';').map((part) => part.trim());
      const separator = pair.indexOf('=');
      const name = pair.slice(0, separator);
      if (attributes.includes('Max-Age=0')) values.delete(name);
      else values.set(name, pair.slice(separator + 1));
    },
  };
}

/** A jar that is signed in to both apps. */
export function signedInJar(): CookieJar {
  return createJar({ [DEMO_ADMIN_COOKIE]: 'ok', [DEMO_WEB_COOKIE]: 'ok' });
}

export interface Recorded {
  method: ApiRequest['method'];
  path: string;
  envelope: Envelope<unknown> | null;
}

/** Wraps a transport and notes every request that succeeded. */
export function recording(inner: Transport): { transport: Transport; log: Recorded[] } {
  const log: Recorded[] = [];
  return {
    log,
    transport: {
      async request<T>(request: ApiRequest): Promise<Envelope<T>> {
        const envelope = await inner.request<T>(request);
        log.push({ method: request.method, path: request.path, envelope });
        return envelope;
      },
      async text(request: ApiRequest): Promise<string> {
        const text = await inner.text(request);
        log.push({ method: request.method, path: request.path, envelope: null });
        return text;
      },
    },
  };
}

export function demoOptions(seed: number, jar: CookieJar = signedInJar(), now: () => number = () => TEST_NOW): DemoOptions {
  return { seed, now, getCookie: jar.getCookie, setCookie: jar.setCookie };
}

export function demoClient(seed: number, jar: CookieJar = signedInJar(), now: () => number = () => TEST_NOW) {
  return createApiClient(createDemoTransport(demoOptions(seed, jar, now)));
}

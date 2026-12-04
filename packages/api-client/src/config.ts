/**
 * Configuration shared by both apps. Read on the server from environment variables, with
 * defaults. Nothing brand or domain specific is hard-coded anywhere else.
 */

export interface ServerConfig {
  /** NETPULSE_BRAND_NAME */
  brandName: string;
  /** NETPULSE_PUBLIC_URL: origin of the public website. */
  publicUrl: string;
  /** NETPULSE_ADMIN_URL: origin of the operations center. */
  adminUrl: string;
  /** NETPULSE_API_URL: public origin of the API, for links and documentation. */
  apiUrl: string;
  /** NETPULSE_API_INTERNAL_URL: where the app server reaches the API. */
  apiInternalUrl: string;
  /** NETPULSE_DEFAULT_LOCALE */
  defaultLocale: string;
  /** NEXT_PUBLIC_NETPULSE_DEMO=1 */
  demo: boolean;
}

/** The part of the configuration that client components may see. */
export type PublicConfig = Pick<ServerConfig, 'brandName' | 'publicUrl' | 'adminUrl' | 'apiUrl' | 'demo'>;

type Env = Record<string, string | undefined>;

function trimUrl(value: string | undefined, fallback: string): string {
  const url = (value ?? '').trim() || fallback;
  return url.replace(/\/+$/, '');
}

/**
 * True when the app was built or started with NEXT_PUBLIC_NETPULSE_DEMO=1. Never on by default.
 * In demo mode no request leaves the app: the fixture provider answers, and every envelope
 * carries meta.demo = true.
 */
export const isDemoMode: boolean = process.env.NEXT_PUBLIC_NETPULSE_DEMO === '1';

export function readServerConfig(env: Env = process.env): ServerConfig {
  return {
    brandName: (env.NETPULSE_BRAND_NAME ?? '').trim() || 'NetPulse',
    publicUrl: trimUrl(env.NETPULSE_PUBLIC_URL, 'http://localhost:3000'),
    adminUrl: trimUrl(env.NETPULSE_ADMIN_URL, 'http://localhost:3001'),
    apiUrl: trimUrl(env.NETPULSE_API_URL, 'http://localhost:8080'),
    apiInternalUrl: trimUrl(env.NETPULSE_API_INTERNAL_URL, 'http://127.0.0.1:8080'),
    defaultLocale: (env.NETPULSE_DEFAULT_LOCALE ?? '').trim() || 'en',
    // Build-time switch (NEXT_PUBLIC_*): server and browser must agree on it.
    demo: env === process.env ? isDemoMode : env.NEXT_PUBLIC_NETPULSE_DEMO === '1',
  };
}

export function toPublicConfig(config: ServerConfig): PublicConfig {
  return {
    brandName: config.brandName,
    publicUrl: config.publicUrl,
    adminUrl: config.adminUrl,
    apiUrl: config.apiUrl,
    demo: config.demo,
  };
}

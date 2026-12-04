import path from 'node:path';
import { fileURLToPath } from 'node:url';

import type { NextConfig } from 'next';

import { STATIC_SECURITY_HEADERS } from '@netpulse/api-client/security';

const repoRoot = path.join(path.dirname(fileURLToPath(import.meta.url)), '..', '..');

// Where the app server reaches the API. Read at build time for the rewrite below. A different
// value at run time is honored by src/proxy.ts, which rewrites /api before this table is used.
const apiInternalUrl = (process.env.NETPULSE_API_INTERNAL_URL ?? 'http://127.0.0.1:8080').replace(
  /\/+$/,
  '',
);

const config: NextConfig = {
  output: 'standalone',
  // The reverse proxy compresses. Compressing here as well would break streaming (SSE).
  compress: false,
  poweredByHeader: false,
  reactStrictMode: true,
  // The repository has its own instructions for coding agents. Next.js must not write a second set.
  agentRules: false,
  devIndicators: false,
  experimental: { agentUpgrade: false },
  // Internal packages are consumed as TypeScript source.
  transpilePackages: ['@netpulse/ui', '@netpulse/api-client', '@netpulse/i18n', '@netpulse/globe'],
  outputFileTracingRoot: repoRoot,
  turbopack: { root: repoRoot },
  async rewrites() {
    return [{ source: '/api/:path*', destination: `${apiInternalUrl}/api/:path*` }];
  },
  async headers() {
    // The Content-Security-Policy carries a nonce per request and is set in src/proxy.ts.
    return [
      {
        source: '/:path*',
        headers: Object.entries(STATIC_SECURITY_HEADERS).map(([key, value]) => ({ key, value })),
      },
    ];
  },
};

export default config;

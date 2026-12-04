import { NextResponse, type NextRequest } from 'next/server';

import { buildCsp, createNonce } from '@netpulse/api-client/security';

/**
 * Runs before every page request.
 *
 * 1. /api/* is passed on to the API at NETPULSE_API_INTERNAL_URL. The value is read per
 *    request, so one image works in every environment.
 * 2. Pages get a Content-Security-Policy with a fresh nonce. Next.js reads the nonce from the
 *    request header and puts it on its own scripts and styles.
 *
 * Route protection is not done here: the server layout of the console asks the API for the
 * session (src/app/(console)/layout.tsx).
 */
export function proxy(request: NextRequest) {
  const { pathname, search } = request.nextUrl;

  if (pathname.startsWith('/api/')) {
    const target = (process.env.NETPULSE_API_INTERNAL_URL ?? 'http://127.0.0.1:8080').replace(
      /\/+$/,
      '',
    );
    return NextResponse.rewrite(new URL(`${target}${pathname}${search}`));
  }

  const nonce = createNonce();
  const csp = buildCsp({
    nonce,
    dev: process.env.NODE_ENV === 'development',
    upgradeInsecureRequests: (process.env.NETPULSE_ADMIN_URL ?? '').startsWith('https://'),
  });

  const requestHeaders = new Headers(request.headers);
  requestHeaders.set('x-nonce', nonce);
  requestHeaders.set('Content-Security-Policy', csp);

  const response = NextResponse.next({ request: { headers: requestHeaders } });
  response.headers.set('Content-Security-Policy', csp);
  // The operations center is never indexed and never cached by a shared cache.
  response.headers.set('X-Robots-Tag', 'noindex, nofollow');
  response.headers.set('Cache-Control', 'private, no-store');
  return response;
}

export const config = {
  matcher: [
    {
      source: '/((?!_next/static|_next/image|favicon.ico|icon|apple-icon|healthz).*)',
      missing: [
        { type: 'header', key: 'next-router-prefetch' },
        { type: 'header', key: 'purpose', value: 'prefetch' },
      ],
    },
  ],
};

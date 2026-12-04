/**
 * Content Security Policy for both apps. Pure functions, used by the proxy.ts of each app.
 *
 * The policy is strict: scripts run only with the nonce of the request ('strict-dynamic' lets
 * the Next.js runtime load its chunks), everything else comes from the own origin. The API is
 * reached through the same origin (rewrite), so connect-src stays 'self'.
 */

export interface CspOptions {
  nonce: string;
  /** Development needs eval (React debugging), inline styles (hot reload) and a websocket. */
  dev?: boolean;
  /** Extra connect-src origins, e.g. a tile or imagery host of the globe. Default none. */
  connectSrc?: string[];
  /** Extra img-src origins. Default none. */
  imgSrc?: string[];
  /** Adds upgrade-insecure-requests. Set when the public URL is https. */
  upgradeInsecureRequests?: boolean;
}

export function buildCsp(options: CspOptions): string {
  const { nonce, dev = false } = options;
  const directives: Record<string, string[]> = {
    'default-src': ["'self'"],
    'script-src': ["'self'", `'nonce-${nonce}'`, "'strict-dynamic'", ...(dev ? ["'unsafe-eval'"] : [])],
    // In development the bundler injects style elements without a nonce. A nonce next to
    // 'unsafe-inline' would switch 'unsafe-inline' off, so development gets no style nonce.
    'style-src': dev ? ["'self'", "'unsafe-inline'"] : ["'self'", `'nonce-${nonce}'`],
    // style="" attributes: positions of overlays, virtual rows and chart canvases are set this
    // way and cannot carry a nonce.
    'style-src-attr': ["'unsafe-inline'"],
    'img-src': ["'self'", 'data:', 'blob:', ...(options.imgSrc ?? [])],
    'font-src': ["'self'"],
    'connect-src': ["'self'", ...(dev ? ['ws:', 'wss:'] : []), ...(options.connectSrc ?? [])],
    'worker-src': ["'self'", 'blob:'],
    'manifest-src': ["'self'"],
    'object-src': ["'none'"],
    'base-uri': ["'self'"],
    'form-action': ["'self'"],
    'frame-ancestors': ["'none'"],
  };
  const parts = Object.entries(directives).map(([name, values]) => `${name} ${values.join(' ')}`);
  if (options.upgradeInsecureRequests) parts.push('upgrade-insecure-requests');
  return parts.join('; ');
}

/** A fresh nonce per request. */
export function createNonce(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  let binary = '';
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

/**
 * Headers that do not depend on the request. Sent with every response.
 *
 * HSTS is not here: the reverse proxy terminates TLS and sets it for the whole host
 * (docs/operations/deployment.md, "Security headers").
 */
export const STATIC_SECURITY_HEADERS: Record<string, string> = {
  'X-Content-Type-Options': 'nosniff',
  'X-Frame-Options': 'DENY',
  'Referrer-Policy': 'strict-origin-when-cross-origin',
  'Permissions-Policy':
    'accelerometer=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), hid=(), idle-detection=(), magnetometer=(), microphone=(), midi=(), payment=(), serial=(), usb=(), xr-spatial-tracking=(), browsing-topics=()',
  'Cross-Origin-Opener-Policy': 'same-origin',
  'Cross-Origin-Resource-Policy': 'same-origin',
};

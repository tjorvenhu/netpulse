/**
 * Interface between the client and the demo fixture provider. The provider (demo/index.ts) is
 * loaded with a dynamic import, so its code is not part of a production bundle unless demo mode
 * is on.
 */

/** Session state of the demo. One cookie per app, because cookies do not separate ports. */
export const DEMO_ADMIN_COOKIE = 'np_demo_admin';
export const DEMO_WEB_COOKIE = 'np_demo_web';
/**
 * Set to "on" once the demo contributor enabled the second factor on the website. From then on
 * a web sign-in asks for DEMO_MFA_CODE, as it does in the operations center.
 */
export const DEMO_WEB_MFA_COOKIE = 'np_demo_web_mfa';

/** Values of the demo session cookies. */
export type DemoSessionState = 'mfa' | 'ok';

/** The second factor the demo accepts. Shown on the demo login page. */
export const DEMO_MFA_CODE = '000000';

/**
 * Credentials for the hint on the demo login pages. The demo accepts any syntactically valid
 * address with a password of at least 8 characters.
 */
export const DEMO_LOGIN_EMAIL = 'operator@demo.example';
export const DEMO_LOGIN_PASSWORD = 'demo-password';

/**
 * Signing in to the operations center with this address plays the first sign-in of a fresh
 * installation: a new password, then a second factor (see DEMO_ADMIN_SETUP_COOKIE).
 */
export const DEMO_SETUP_EMAIL = 'first-admin@demo.example';

/**
 * What the first sign-in of DEMO_SETUP_EMAIL still needs. Set by the sign-in with that address,
 * changed by the password change and by turning the authenticator app on, gone after sign-out.
 */
export const DEMO_ADMIN_SETUP_COOKIE = 'np_demo_admin_setup';

/** Values of DEMO_ADMIN_SETUP_COOKIE. "done" keeps the identity of the first administrator. */
export type DemoSetupState = 'password-factor' | 'password' | 'factor' | 'done';

export interface DemoOptions {
  /** Returns the Cookie header (server) or document.cookie (browser). Default: document.cookie. */
  getCookie?: () => string;
  /** Writes one cookie. Default: document.cookie = value. A no-op on the server. */
  setCookie?: (cookie: string) => void;
  /** Clock. Default Date.now. Tests pass a fixed time. */
  now?: () => number;
  /** Seed of the synthetic world. Same seed and same clock give the same data. */
  seed?: number;
  /** Artificial delay per request in ms, so loading states are visible. Default 0. */
  latencyMs?: number;
}

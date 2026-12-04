import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { cpSync, existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  buildServer,
  cleanEnv,
  clickhouseProblem,
  createClickHouse,
  createPostgres,
  deleteNatsStreams,
  freePort,
  natsPrefix,
  natsProblem,
  postgresProblem,
  settings,
  startProcess,
  waitForOk,
  E2E,
  STAFF_PASSWORD,
  type Running,
} from './stack';

/**
 * The real stack for the passkey ceremonies:
 *
 * - throwaway databases in the shared development servers (PostgreSQL, ClickHouse) and a NATS
 *   prefix of its own, all removed again at the end;
 * - netpulse-server with the API role on a free port, mail to the log, the first administrator
 *   from NETPULSE_BOOTSTRAP_EMAIL;
 * - the website and the operations center as standalone servers (normal build, no demo).
 *
 * WebAuthn needs a domain as relying party id, an IP address does not work. Both apps run on
 * http://localhost (a secure context) on ports of their own: one host, so passkeys.go gives
 * both the relying party id "localhost", and both session cookies live side by side. A
 * subdomain such as admin.localhost cannot share that id in a browser ("localhost" is no
 * registrable domain); passkeys_test.go covers that rule.
 *
 * Without PostgreSQL, ClickHouse or NATS the suite skips itself (NETPULSE_PASSKEY_E2E_SKIP), or
 * fails with NETPULSE_PASSKEY_E2E_REQUIRE=1 (CI).
 * NETPULSE_PASSKEY_E2E_SKIP_BUILD=1 reuses the app builds of a former run (they must be normal
 * builds, the tests fail on a demo build).
 */

const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, '..', '..');
const logDir = path.join(here, 'logs');

type AppName = 'web' | 'admin';

function buildApp(app: AppName) {
  const env = cleanEnv();
  env['NEXT_TELEMETRY_DISABLED'] = '1';
  const result = spawnSync('pnpm', ['--filter', `@netpulse/${app}`, 'build'], {
    cwd: repoRoot,
    stdio: 'inherit',
    shell: process.platform === 'win32',
    env,
  });
  if (result.status !== 0) throw new Error(`build of ${app} failed`);
}

/** The standalone output lacks static assets and public/. The Dockerfiles copy them the same way. */
function standaloneServer(app: AppName): string {
  const appDir = path.join(repoRoot, 'apps', app);
  const standaloneApp = path.join(appDir, '.next', 'standalone', 'apps', app);
  const server = path.join(standaloneApp, 'server.js');
  if (!existsSync(server)) {
    throw new Error(`${server} is missing. Build ${app} or unset NETPULSE_PASSKEY_E2E_SKIP_BUILD.`);
  }
  cpSync(path.join(appDir, '.next', 'static'), path.join(standaloneApp, '.next', 'static'), {
    recursive: true,
  });
  if (existsSync(path.join(appDir, 'public'))) {
    cpSync(path.join(appDir, 'public'), path.join(standaloneApp, 'public'), { recursive: true });
  }
  return server;
}

/** The one-time password of the first administrator, from the JSON log of the server. */
function bootstrapPassword(log: string): string {
  for (const line of log.split('\n')) {
    if (!line.includes('one_time_password')) continue;
    const entry = JSON.parse(line) as { one_time_password?: string };
    if (entry.one_time_password) return entry.one_time_password;
  }
  throw new Error('the server did not log the first administrator');
}

/**
 * The first administrator sets a new password, as docs/api/authentication.md describes for the
 * first sign-in. The operations center has no page for it, so it happens through the API.
 */
async function prepareStaff(apiUrl: string, adminUrl: string, email: string, oneTime: string) {
  const headers = { 'Content-Type': 'application/json', Origin: adminUrl, 'X-NP-CSRF': '1' };
  const login = await fetch(`${apiUrl}/api/admin/v1/auth/login`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ email, password: oneTime }),
  });
  if (!login.ok) throw new Error(`staff login: ${login.status} ${await login.text()}`);
  const cookie = login.headers
    .getSetCookie()
    .map((value) => value.split(';')[0] ?? '')
    .find((value) => value.startsWith('np_admin_session='));
  if (!cookie) throw new Error('staff login set no session cookie');
  const change = await fetch(`${apiUrl}/api/admin/v1/auth/password/change`, {
    method: 'POST',
    headers: { ...headers, Cookie: cookie },
    body: JSON.stringify({ current_password: oneTime, new_password: STAFF_PASSWORD }),
  });
  if (!change.ok) throw new Error(`staff password change: ${change.status} ${await change.text()}`);
}

export default async function globalSetup(): Promise<() => Promise<void>> {
  const problem = (await postgresProblem()) ?? (await clickhouseProblem()) ?? (await natsProblem());
  if (problem) {
    if (process.env['NETPULSE_PASSKEY_E2E_REQUIRE'] === '1') throw new Error(problem);
    console.warn(`\n[passkey-e2e] skipped: ${problem}\n`);
    process.env[E2E.skip] = problem;
    return async () => undefined;
  }

  const cleanups: Array<() => Promise<unknown>> = [];
  const teardown = async () => {
    for (const cleanup of cleanups.reverse()) {
      try {
        await cleanup();
      } catch (error) {
        console.warn(`[passkey-e2e] cleanup: ${String(error)}`);
      }
    }
  };

  try {
    rmSync(logDir, { recursive: true, force: true });
    mkdirSync(logDir, { recursive: true });
    const work = mkdtempSync(path.join(tmpdir(), 'netpulse-passkey-e2e-'));
    cleanups.push(async () => rmSync(work, { recursive: true, force: true }));

    const binary = buildServer(repoRoot, work);
    if (process.env['NETPULSE_PASSKEY_E2E_SKIP_BUILD'] !== '1') {
      buildApp('web');
      buildApp('admin');
    }

    const postgres = await createPostgres();
    cleanups.push(postgres.drop);
    const clickhouse = await createClickHouse();
    cleanups.push(clickhouse.drop);
    const prefix = natsPrefix();
    cleanups.push(() => deleteNatsStreams(prefix));

    const [apiPort, webPort, adminPort] = [await freePort(), await freePort(), await freePort()];
    const apiUrl = `http://127.0.0.1:${apiPort}`;
    const webUrl = `http://localhost:${webPort}`;
    const adminUrl = `http://localhost:${adminPort}`;
    const run = randomBytes(4).toString('hex');
    const staffEmail = `staff-${run}@example.org`;

    const running: Running[] = [];
    cleanups.push(() => Promise.all(running.map((child) => child.stop())));

    const serverLog = path.join(logDir, 'server.log');
    const server = startProcess('netpulse-server', binary, [], {
      cwd: work,
      logFile: serverLog,
      env: {
        ...cleanEnv(),
        NETPULSE_ROLES: 'api',
        NETPULSE_LISTEN: `127.0.0.1:${apiPort}`,
        NETPULSE_DATABASE_URL: postgres.url,
        NETPULSE_CLICKHOUSE_URL: clickhouse.url,
        NETPULSE_NATS_URL: settings.natsUrl,
        NETPULSE_NATS_PREFIX: prefix,
        NETPULSE_SHARED_STATE: 'memory',
        NETPULSE_SECRET_KEY: randomBytes(32).toString('base64'),
        NETPULSE_PUBLIC_URL: webUrl,
        NETPULSE_ADMIN_URL: adminUrl,
        NETPULSE_API_URL: `http://localhost:${apiPort}`,
        NETPULSE_AGENT_URL: `http://localhost:${apiPort}`,
        NETPULSE_PUBLIC_REGISTRATION: 'true',
        NETPULSE_BOOTSTRAP_EMAIL: staffEmail,
        // The apps proxy /api to the server and pass X-Forwarded-For on. Each browser context
        // sends an address of its own (support.ts), so the tests do not share the sign-in
        // limit of one address, as different people would not.
        NETPULSE_TRUSTED_PROXIES: '127.0.0.0/8,::1/128',
        // No outbound feed: the suite must not reach the Internet.
        NETPULSE_DATA_DIR: path.join(work, 'data'),
        NETPULSE_GEOIP_AUTO_DOWNLOAD: 'false',
        NETPULSE_RIPESTAT_MODE: 'off',
        NETPULSE_DISCOVERY_SYNC: 'false',
        NETPULSE_RIS_URL: 'off',
        NETPULSE_RPKI_URL: 'off',
        NETPULSE_RIPESTAT_URL: 'off',
      },
    });
    running.push(server);
    await waitForOk(`${apiUrl}/readyz`, server);
    await prepareStaff(apiUrl, adminUrl, staffEmail, bootstrapPassword(server.output()));

    const appEnv = {
      ...cleanEnv(),
      NODE_ENV: 'production',
      HOSTNAME: '127.0.0.1',
      NETPULSE_PUBLIC_URL: webUrl,
      NETPULSE_ADMIN_URL: adminUrl,
      NETPULSE_API_URL: `http://localhost:${apiPort}`,
      NETPULSE_API_INTERNAL_URL: apiUrl,
      NETPULSE_DEFAULT_LOCALE: 'en',
    };
    for (const [app, port] of [
      ['web', webPort],
      ['admin', adminPort],
    ] as const) {
      const script = standaloneServer(app);
      const started = startProcess(app, process.execPath, [script], {
        cwd: path.dirname(script),
        logFile: path.join(logDir, `${app}.log`),
        env: { ...appEnv, PORT: String(port) },
      });
      running.push(started);
      await waitForOk(`http://127.0.0.1:${port}/healthz`, started, 60_000);
    }

    // Worker processes inherit the environment of this process.
    process.env[E2E.webUrl] = webUrl;
    process.env[E2E.adminUrl] = adminUrl;
    process.env[E2E.serverLog] = serverLog;
    process.env[E2E.run] = run;
    process.env[E2E.staffEmail] = staffEmail;
  } catch (error) {
    await teardown();
    throw error;
  }
  return teardown;
}

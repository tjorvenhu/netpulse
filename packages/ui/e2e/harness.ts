import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { cpSync, existsSync } from 'node:fs';
import { createServer } from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

/**
 * Global setup of the browser suites of apps/web and apps/admin. Builds the app with
 * NEXT_PUBLIC_NETPULSE_DEMO=1 and starts its standalone server on a free port, the way the
 * container image runs it. The demo transport answers every API call from fixtures, so no
 * backend and no network are needed.
 *
 * NETPULSE_E2E_SKIP_BUILD=1 reuses an existing build. It has to be a demo build: the suites
 * check the demo banner and fail on a normal one.
 */

export type AppName = 'web' | 'admin';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', '..');

/** Environment variable that carries the URL of the running app to the test workers. */
export const URL_ENV = 'NETPULSE_E2E_URL';

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      server.close(() => {
        if (address && typeof address === 'object') resolve(address.port);
        else reject(new Error('no free port'));
      });
    });
  });
}

function build(app: AppName) {
  const result = spawnSync('pnpm', ['--filter', `@netpulse/${app}`, 'build'], {
    cwd: repoRoot,
    stdio: 'inherit',
    shell: process.platform === 'win32',
    env: { ...process.env, NEXT_PUBLIC_NETPULSE_DEMO: '1', NEXT_TELEMETRY_DISABLED: '1' },
  });
  if (result.status !== 0) throw new Error(`demo build of ${app} failed`);
}

/** The standalone output lacks static assets and public/. The Dockerfiles copy them the same way. */
function prepareStandalone(app: AppName): string {
  const appDir = path.join(repoRoot, 'apps', app);
  const standaloneApp = path.join(appDir, '.next', 'standalone', 'apps', app);
  const server = path.join(standaloneApp, 'server.js');
  if (!existsSync(server)) {
    throw new Error(`${server} is missing. Build ${app} first or unset NETPULSE_E2E_SKIP_BUILD.`);
  }
  cpSync(path.join(appDir, '.next', 'static'), path.join(standaloneApp, '.next', 'static'), {
    recursive: true,
  });
  if (existsSync(path.join(appDir, 'public'))) {
    cpSync(path.join(appDir, 'public'), path.join(standaloneApp, 'public'), { recursive: true });
  }
  return server;
}

async function waitForHealth(url: string, child: ChildProcess, output: () => string) {
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      throw new Error(`server at ${url} exited with ${child.exitCode}:\n${output()}`);
    }
    try {
      const response = await fetch(`${url}/healthz`, { signal: AbortSignal.timeout(2_000) });
      if (response.ok) return;
    } catch {
      // not listening yet
    }
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw new Error(`server at ${url} did not become healthy:\n${output()}`);
}

/** Returns the global setup function for one app. Its teardown stops the server. */
export function demoAppSetup(app: AppName): () => Promise<() => Promise<void>> {
  return async () => {
    if (process.env['NETPULSE_E2E_SKIP_BUILD'] !== '1') build(app);

    const port = await freePort();
    const url = `http://127.0.0.1:${port}`;
    const server = prepareStandalone(app);
    const child = spawn(process.execPath, [server], {
      cwd: path.dirname(server),
      stdio: ['ignore', 'pipe', 'pipe'],
      env: {
        ...process.env,
        NODE_ENV: 'production',
        PORT: String(port),
        HOSTNAME: '127.0.0.1',
        NEXT_PUBLIC_NETPULSE_DEMO: '1',
        NETPULSE_PUBLIC_URL: url,
        NETPULSE_ADMIN_URL: url,
        NETPULSE_API_URL: url,
        NETPULSE_DEFAULT_LOCALE: 'en',
        // The component reference of the operations center (/dev/ui) is part of the scan.
        NETPULSE_DEV_UI: '1',
        // Demo mode answers from fixtures. A request that leaks to the API anyway fails at once
        // on the discard port instead of reaching a server that happens to run on this machine.
        NETPULSE_API_INTERNAL_URL: 'http://127.0.0.1:9',
      },
    });
    let log = '';
    child.stdout?.on('data', (chunk: Buffer) => (log += chunk.toString()));
    child.stderr?.on('data', (chunk: Buffer) => (log += chunk.toString()));

    const stop = () =>
      new Promise<void>((resolve) => {
        if (child.exitCode !== null) return resolve();
        child.once('exit', () => resolve());
        child.kill();
      });

    try {
      await waitForHealth(url, child, () => log);
    } catch (error) {
      await stop();
      throw error;
    }
    // Worker processes inherit the environment of this process.
    process.env[URL_ENV] = url;
    return stop;
  };
}

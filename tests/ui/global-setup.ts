import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { cpSync, existsSync } from 'node:fs';
import { createServer } from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

/**
 * Builds both apps in demo mode and starts their standalone servers on free ports, the way the
 * container images run them. The URLs go to the test workers through the environment.
 *
 * NETPULSE_UI_SKIP_BUILD=1 reuses an existing build. It must be a demo build: the tests check
 * the demo banner and fail on a normal one.
 */

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');

type AppName = 'web' | 'admin';

interface RunningApp {
  url: string;
  stop: () => Promise<void>;
}

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      server.close(() => {
        if (address && typeof address === 'object') resolve(address.port);
        else reject(new Error('no port'));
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
    throw new Error(`${server} is missing. Build ${app} first or unset NETPULSE_UI_SKIP_BUILD.`);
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

async function start(app: AppName, port: number, env: Record<string, string>): Promise<RunningApp> {
  const server = prepareStandalone(app);
  const url = `http://127.0.0.1:${port}`;
  const child = spawn(process.execPath, [server], {
    cwd: path.dirname(server),
    stdio: ['ignore', 'pipe', 'pipe'],
    env: {
      ...process.env,
      ...env,
      NODE_ENV: 'production',
      PORT: String(port),
      HOSTNAME: '127.0.0.1',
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
  return { url, stop };
}

export default async function globalSetup(): Promise<() => Promise<void>> {
  if (process.env['NETPULSE_UI_SKIP_BUILD'] !== '1') {
    build('web');
    build('admin');
  }

  const [webPort, adminPort] = [await freePort(), await freePort()];
  const webUrl = `http://127.0.0.1:${webPort}`;
  const adminUrl = `http://127.0.0.1:${adminPort}`;
  const env = {
    NEXT_PUBLIC_NETPULSE_DEMO: '1',
    NETPULSE_PUBLIC_URL: webUrl,
    NETPULSE_ADMIN_URL: adminUrl,
    NETPULSE_API_URL: webUrl,
    NETPULSE_DEFAULT_LOCALE: 'en',
    // Demo mode answers from fixtures. A request that leaks to the API anyway fails at once
    // on the discard port instead of reaching a server that happens to run on this machine.
    NETPULSE_API_INTERNAL_URL: 'http://127.0.0.1:9',
  };

  const running: RunningApp[] = [];
  const stopAll = async () => {
    await Promise.all(running.map((app) => app.stop()));
  };
  try {
    running.push(await start('web', webPort, env));
    running.push(await start('admin', adminPort, env));
  } catch (error) {
    await stopAll();
    throw error;
  }

  // Worker processes inherit the environment of this process.
  process.env['NETPULSE_UI_WEB_URL'] = webUrl;
  process.env['NETPULSE_UI_ADMIN_URL'] = adminUrl;
  return stopAll;
}

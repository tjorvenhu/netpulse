import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { createWriteStream, existsSync } from 'node:fs';
import { connect, createServer, type Socket } from 'node:net';
import { homedir } from 'node:os';
import path from 'node:path';

import pg from 'pg';

/**
 * The pieces the global setup puts together: throwaway databases in the shared development
 * servers (CLAUDE.md), the server binary, and processes with their logs.
 */

/** Names of the variables the global setup hands to the workers. */
export const E2E = {
  skip: 'NETPULSE_PASSKEY_E2E_SKIP',
  webUrl: 'NETPULSE_PASSKEY_E2E_WEB_URL',
  adminUrl: 'NETPULSE_PASSKEY_E2E_ADMIN_URL',
  serverLog: 'NETPULSE_PASSKEY_E2E_SERVER_LOG',
  run: 'NETPULSE_PASSKEY_E2E_RUN',
  staffEmail: 'NETPULSE_PASSKEY_E2E_STAFF_EMAIL',
} as const;

/** Test password of the first administrator in a throwaway database. */
export const STAFF_PASSWORD = 'staff passkey e2e 2026';

export const env = (key: string, fallback: string) => process.env[key]?.trim() || fallback;

/** Same defaults as backend/internal/testdb. */
export const settings = {
  postgresUrl: env(
    'NETPULSE_TEST_POSTGRES_URL',
    'postgres://netpulse:netpulse-dev@127.0.0.1:55432/postgres?sslmode=disable',
  ),
  clickhouseAddr: env('NETPULSE_TEST_CLICKHOUSE_ADDR', '127.0.0.1:59000'),
  clickhouseUser: env('NETPULSE_TEST_CLICKHOUSE_USER', 'netpulse'),
  clickhousePassword: env('NETPULSE_TEST_CLICKHOUSE_PASSWORD', 'netpulse-dev'),
  /** The HTTP port of the same ClickHouse server, only to create and drop the database. */
  clickhouseHttp: env('NETPULSE_TEST_CLICKHOUSE_HTTP_URL', 'http://127.0.0.1:58123'),
  natsUrl: env('NETPULSE_TEST_NATS_URL', 'nats://127.0.0.1:54222'),
};

export const randomName = () => `np_test_${randomBytes(6).toString('hex')}`;

export function freePort(): Promise<number> {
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

// ---------------------------------------------------------------------------
// PostgreSQL
// ---------------------------------------------------------------------------

async function withAdmin<T>(fn: (client: pg.Client) => Promise<T>): Promise<T> {
  const client = new pg.Client({
    connectionString: settings.postgresUrl,
    connectionTimeoutMillis: 3_000,
  });
  await client.connect();
  try {
    return await fn(client);
  } finally {
    await client.end();
  }
}

/** Null when PostgreSQL answers, the reason otherwise. */
export async function postgresProblem(): Promise<string | null> {
  try {
    await withAdmin((client) => client.query('SELECT 1'));
    return null;
  } catch (error) {
    return `PostgreSQL at ${new URL(settings.postgresUrl).host} is not reachable (${String(error)})`;
  }
}

/** An empty database. The server applies its migrations itself, as in production. */
export async function createPostgres(): Promise<{ url: string; drop: () => Promise<void> }> {
  const name = randomName();
  await withAdmin((client) => client.query(`CREATE DATABASE ${name}`));
  const url = new URL(settings.postgresUrl);
  url.pathname = `/${name}`;
  return {
    url: url.toString(),
    drop: () =>
      withAdmin((client) => client.query(`DROP DATABASE IF EXISTS ${name} WITH (FORCE)`)).then(
        () => undefined,
      ),
  };
}

// ---------------------------------------------------------------------------
// ClickHouse
// ---------------------------------------------------------------------------

async function clickhouse(statement: string): Promise<void> {
  const response = await fetch(settings.clickhouseHttp, {
    method: 'POST',
    headers: {
      'X-ClickHouse-User': settings.clickhouseUser,
      'X-ClickHouse-Key': settings.clickhousePassword,
    },
    body: statement,
    signal: AbortSignal.timeout(10_000),
  });
  if (!response.ok) throw new Error(`ClickHouse: ${response.status} ${await response.text()}`);
}

export async function clickhouseProblem(): Promise<string | null> {
  try {
    await clickhouse('SELECT 1');
    return null;
  } catch (error) {
    return `ClickHouse at ${settings.clickhouseHttp} is not reachable (${String(error)})`;
  }
}

/** An empty database and the native URL the server connects with. */
export async function createClickHouse(): Promise<{ url: string; drop: () => Promise<void> }> {
  const name = randomName();
  await clickhouse(`CREATE DATABASE ${name}`);
  const url = new URL(`clickhouse://${settings.clickhouseAddr}/${name}`);
  url.username = settings.clickhouseUser;
  url.password = settings.clickhousePassword;
  return { url: url.toString(), drop: () => clickhouse(`DROP DATABASE IF EXISTS ${name}`) };
}

// ---------------------------------------------------------------------------
// NATS: a few lines of the client protocol, enough for JetStream API requests
// ---------------------------------------------------------------------------

class NatsClient {
  private buffer = Buffer.alloc(0);
  private readonly replies = new Map<string, (payload: string) => void>();
  private readonly pongs: Array<() => void> = [];
  private readonly inbox = `_INBOX.${randomBytes(8).toString('hex')}`;
  private seq = 0;

  private constructor(private readonly socket: Socket) {
    socket.on('data', (chunk: Buffer) => {
      this.buffer = Buffer.concat([this.buffer, chunk]);
      this.parse();
    });
  }

  static async open(natsUrl: string): Promise<NatsClient> {
    const url = new URL(natsUrl);
    const socket = connect({ host: url.hostname, port: Number(url.port || 4222) });
    await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('NATS: connect timed out')), 3_000);
      socket.once('connect', () => {
        clearTimeout(timer);
        resolve();
      });
      socket.once('error', (error) => {
        clearTimeout(timer);
        reject(error);
      });
    });
    socket.on('error', () => undefined);
    const client = new NatsClient(socket);
    socket.write(
      `CONNECT {"verbose":false,"pedantic":false,"lang":"node","version":"0.0.0","protocol":1}\r\n` +
        `SUB ${client.inbox}.* 1\r\n`,
    );
    await client.ping();
    return client;
  }

  private parse() {
    for (;;) {
      const end = this.buffer.indexOf('\r\n');
      if (end < 0) return;
      const line = this.buffer.subarray(0, end).toString();
      if (line.startsWith('MSG ')) {
        const parts = line.split(' ');
        const size = Number(parts[parts.length - 1]);
        if (this.buffer.length < end + 2 + size + 2) return;
        const payload = this.buffer.subarray(end + 2, end + 2 + size).toString();
        this.buffer = this.buffer.subarray(end + 2 + size + 2);
        const subject = parts[1] ?? '';
        const reply = this.replies.get(subject);
        this.replies.delete(subject);
        reply?.(payload);
        continue;
      }
      this.buffer = this.buffer.subarray(end + 2);
      if (line === 'PING') this.socket.write('PONG\r\n');
      else if (line === 'PONG') this.pongs.shift()?.();
    }
  }

  private ping(): Promise<void> {
    return this.within(
      new Promise<void>((resolve) => {
        this.pongs.push(resolve);
        this.socket.write('PING\r\n');
      }),
      'PING',
    );
  }

  private within<T>(promise: Promise<T>, what: string): Promise<T> {
    return Promise.race([
      promise,
      new Promise<T>((_, reject) =>
        setTimeout(() => reject(new Error(`NATS: no answer to ${what}`)), 5_000),
      ),
    ]);
  }

  request(subject: string, body: string): Promise<string> {
    this.seq += 1;
    const reply = `${this.inbox}.${this.seq}`;
    const answer = new Promise<string>((resolve) => this.replies.set(reply, resolve));
    const bytes = Buffer.byteLength(body);
    this.socket.write(`PUB ${subject} ${reply} ${bytes}\r\n${body}\r\n`);
    return this.within(answer, subject);
  }

  close() {
    this.socket.destroy();
  }
}

export async function natsProblem(): Promise<string | null> {
  try {
    (await NatsClient.open(settings.natsUrl)).close();
    return null;
  } catch (error) {
    return `NATS at ${settings.natsUrl} is not reachable (${String(error)})`;
  }
}

/** A prefix of its own for streams and subjects, like testdb.NATS. */
export const natsPrefix = () => `PK${randomBytes(6).toString('hex').toUpperCase()}`;

/** Deletes the streams and key-value buckets the server made under the prefix. */
export async function deleteNatsStreams(prefix: string): Promise<string[]> {
  const client = await NatsClient.open(settings.natsUrl);
  try {
    const names: string[] = [];
    for (let offset = 0; ;) {
      const page = JSON.parse(
        await client.request('$JS.API.STREAM.NAMES', JSON.stringify({ offset })),
      ) as { streams?: string[] | null; total?: number };
      const streams = page.streams ?? [];
      names.push(...streams);
      offset += streams.length;
      if (streams.length === 0 || offset >= (page.total ?? 0)) break;
    }
    const ours = names.filter(
      (name) => name.startsWith(`${prefix}_`) || name.startsWith(`KV_${prefix}_`),
    );
    for (const name of ours) await client.request(`$JS.API.STREAM.DELETE.${name}`, '');
    return ours;
  } finally {
    client.close();
  }
}

// ---------------------------------------------------------------------------
// Build and processes
// ---------------------------------------------------------------------------

/** go from NETPULSE_GO, the PATH, or the place CLAUDE.md names (~/sdk/go/bin). */
function goBinary(): string {
  const explicit = process.env['NETPULSE_GO'];
  if (explicit) return explicit;
  if (spawnSync('go', ['version'], { stdio: 'ignore' }).status === 0) return 'go';
  const fallback = path.join(
    homedir(),
    'sdk',
    'go',
    'bin',
    process.platform === 'win32' ? 'go.exe' : 'go',
  );
  if (existsSync(fallback)) return fallback;
  throw new Error('Go is not in the PATH. Set NETPULSE_GO to the go binary.');
}

export function buildServer(repoRoot: string, outDir: string): string {
  const out = path.join(
    outDir,
    process.platform === 'win32' ? 'netpulse-server.exe' : 'netpulse-server',
  );
  const result = spawnSync(goBinary(), ['build', '-o', out, './cmd/netpulse-server'], {
    cwd: path.join(repoRoot, 'backend'),
    stdio: 'inherit',
    env: { ...process.env, CGO_ENABLED: '0' },
  });
  if (result.status !== 0) throw new Error('go build of netpulse-server failed');
  return out;
}

/** The environment of this process without NETPULSE_* values, so that none leaks into a child. */
export function cleanEnv(): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value === undefined || key.startsWith('NETPULSE_') || key.startsWith('NEXT_PUBLIC_'))
      continue;
    out[key] = value;
  }
  return out;
}

export interface Running {
  name: string;
  child: ChildProcess;
  /** Everything the process wrote so far. */
  output: () => string;
  stop: () => Promise<void>;
}

/** Starts a process whose output goes to memory and to logFile. */
export function startProcess(
  name: string,
  command: string,
  args: string[],
  options: { cwd: string; env: Record<string, string>; logFile: string },
): Running {
  const child = spawn(command, args, {
    cwd: options.cwd,
    env: options.env,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const file = createWriteStream(options.logFile);
  let log = '';
  const collect = (chunk: Buffer) => {
    log += chunk.toString();
    file.write(chunk);
  };
  child.stdout?.on('data', collect);
  child.stderr?.on('data', collect);
  const stop = () =>
    new Promise<void>((resolve) => {
      const done = () => {
        file.end(() => resolve());
      };
      if (child.exitCode !== null || child.signalCode !== null) {
        done();
        return;
      }
      child.once('exit', done);
      child.kill();
    });
  return { name, child, output: () => log, stop };
}

/** Waits until url answers 200, or fails with the output of the process. */
export async function waitForOk(url: string, running: Running, timeoutMs = 120_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (running.child.exitCode !== null) {
      throw new Error(
        `${running.name} exited with ${running.child.exitCode}:\n${running.output()}`,
      );
    }
    try {
      const response = await fetch(url, { signal: AbortSignal.timeout(2_000) });
      if (response.ok) return;
    } catch {
      // not listening yet
    }
    await new Promise((resolve) => setTimeout(resolve, 300));
  }
  throw new Error(`${running.name} did not answer at ${url}:\n${running.output().slice(-4000)}`);
}

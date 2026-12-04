import { ApiError } from '../errors';
import { createJar, demoClient, TEST_NOW } from './testkit';

const SEED = 57;

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (caught: unknown) => caught,
  );
  expect(error).toBeInstanceOf(ApiError);
  return error as ApiError;
}

describe('own API keys', () => {
  it('needs a web session', async () => {
    const client = demoClient(SEED, createJar());
    for (const call of [
      client.public.me.apiKeys.list(),
      client.public.me.notifications.channels.list(),
    ]) {
      expect((await problemOf(call)).code).toBe('unauthenticated');
    }
  });

  it('creates a key, shows it once, rotates and revokes it', async () => {
    const client = demoClient(SEED);
    const before = (await client.public.me.apiKeys.list()).data;
    expect(before.length).toBeGreaterThan(0);
    expect(before.every((key) => !('key' in key))).toBe(true);

    const created = await client.public.me.apiKeys.create({
      name: '  Grafana  ',
      scopes: ['read', 'explore'],
    });
    expect(created.data.name).toBe('Grafana');
    expect(created.data.key).toMatch(new RegExp(`^np_${created.data.prefix}_[a-z2-7]{32}$`));
    expect(created.data.rate_limit_per_min).toBe(120);
    const listed = (await client.public.me.apiKeys.list()).data;
    expect(listed[0]?.id).toBe(created.data.id);
    expect(JSON.stringify(listed)).not.toContain(created.data.key);

    const rotated = await client.public.me.apiKeys.rotate(created.data.id);
    expect(rotated.data.id).not.toBe(created.data.id);
    expect(rotated.data.scopes).toEqual(['read', 'explore']);
    const old = (await client.public.me.apiKeys.list()).data.find(
      (key) => key.id === created.data.id,
    );
    expect(old?.revoked_at).not.toBeNull();

    await client.public.me.apiKeys.revoke(rotated.data.id);
    const again = await problemOf(client.public.me.apiKeys.revoke(rotated.data.id));
    expect(again.status).toBe(404);
  });

  it('validates like the server', async () => {
    const client = demoClient(SEED);
    expect(
      (await problemOf(client.public.me.apiKeys.create({ name: ' ' }))).fieldErrors,
    ).toHaveProperty('name');
    const past = await problemOf(
      client.public.me.apiKeys.create({
        name: 'x',
        expires_at: new Date(TEST_NOW - 1000).toISOString(),
      }),
    );
    expect(past.fieldErrors).toHaveProperty('expires_at');
  });
});

describe('own notification channels and rules', () => {
  it('never returns the configuration', async () => {
    const client = demoClient(SEED);
    const created = await client.public.me.notifications.channels.create({
      name: 'Pager',
      kind: 'webhook',
      config: { url: 'https://hooks.example.org/secret-path', secret: 'top-secret-signing-key' },
    });
    expect(created.data.config_summary).toBe('hooks.example.org');
    expect(created.data.verified_at).toBeNull();
    const listed = JSON.stringify((await client.public.me.notifications.channels.list()).data);
    expect(listed).not.toContain('secret-path');
    expect(listed).not.toContain('top-secret');
  });

  it('collects every field problem of a channel in one answer', async () => {
    const client = demoClient(SEED);
    const problem = await problemOf(
      client.public.me.notifications.channels.create({
        name: '',
        kind: 'matrix',
        config: { homeserver: 'http://x' },
      }),
    );
    expect(problem.status).toBe(400);
    expect(Object.keys(problem.fieldErrors).sort()).toEqual([
      'config.access_token',
      'config.homeserver',
      'config.room_id',
      'name',
    ]);
    const kind = await problemOf(
      client.public.me.notifications.channels.create({
        name: 'x',
        kind: 'pigeon' as 'email',
        config: {},
      }),
    );
    expect(kind.fieldErrors).toHaveProperty('kind');
  });

  it('asks for verification again after a new config, and deletes rules with their channel', async () => {
    const client = demoClient(SEED + 1);
    const channels = (await client.public.me.notifications.channels.list()).data;
    const verified = channels.find((channel) => channel.verified_at !== null);
    expect(verified).toBeDefined();
    const renamed = await client.public.me.notifications.channels.update(verified?.id ?? '', {
      name: 'Renamed',
    });
    expect(renamed.data.verified_at).not.toBeNull();
    const moved = await client.public.me.notifications.channels.update(verified?.id ?? '', {
      config: { address: 'Other@Example.org' },
    });
    expect(moved.data.verified_at).toBeNull();
    expect(moved.data.config_summary).toBe('other@example.org');

    const rule = await client.public.me.notifications.rules.create({
      channel_id: moved.data.id,
      name: 'Critical only',
      filter: { min_severity: 'critical', countries: ['de'] },
    });
    expect(rule.data.cooldown_sec).toBe(900);
    expect(rule.data.digest).toBe('immediate');
    expect(rule.data.filter.countries).toEqual(['DE']);
    const changed = await client.public.me.notifications.rules.update(rule.data.id, {
      enabled: false,
      digest: 'daily',
    });
    expect(changed.data.enabled).toBe(false);
    expect(changed.data.digest).toBe('daily');

    await client.public.me.notifications.channels.remove(moved.data.id);
    const rules = (await client.public.me.notifications.rules.list()).data;
    expect(rules.some((entry) => entry.channel_id === moved.data.id)).toBe(false);
  });

  it('refuses foreign channels and bad filters', async () => {
    const client = demoClient(SEED);
    const foreign = await problemOf(
      client.public.me.notifications.rules.create({
        channel_id: '0190a6f0-0000-7000-8000-000000000000',
        name: 'x',
      }),
    );
    expect(foreign.fieldErrors).toHaveProperty('channel_id');
    const [channel] = (await client.public.me.notifications.channels.list()).data;
    const bad = await problemOf(
      client.public.me.notifications.rules.create({
        channel_id: channel?.id ?? '',
        name: 'x',
        cooldown_sec: 5,
        filter: { asns: [0] },
      }),
    );
    expect(Object.keys(bad.fieldErrors).sort()).toEqual(['cooldown_sec', 'filter.asns']);
  });
});

describe('reports', () => {
  it('works without a session and is limited to five per hour', async () => {
    const client = demoClient(SEED + 2, createJar());
    const empty = await problemOf(client.public.reports.create({ kind: 'opt_out' }));
    expect(empty.fieldErrors).toHaveProperty('message');
    const kind = await problemOf(
      client.public.reports.create({ kind: 'spam' as 'other', subject: 'x' }),
    );
    expect(kind.fieldErrors).toHaveProperty('kind');

    for (let i = 0; i < 5; i += 1) {
      const receipt = await client.public.reports.create({
        kind: 'opt_out',
        subject: '192.0.2.0/24',
        contact: 'noc@example.org',
      });
      expect(receipt.data.status).toBe('open');
    }
    const limited = await problemOf(client.public.reports.create({ kind: 'abuse', subject: 'x' }));
    expect(limited.status).toBe(429);
    expect(limited.code).toBe('rate_limited');
    expect(limited.problem.retry_after_sec).toBeGreaterThan(0);
  });
});

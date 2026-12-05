import { describe, expect, it } from 'vitest';

import { ApiError } from '../errors';
import {
  DEMO_AVAILABLE_VERSION,
  DEMO_INSTALLED_VERSION,
  DEMO_UPDATE_STEPS,
} from './server-update';
import { demoClient, signedInJar, TEST_NOW } from './testkit';
import { SECOND } from './rng';

async function problemOf(call: Promise<unknown>): Promise<ApiError> {
  const error = await call.then(
    () => null,
    (reason: unknown) => reason,
  );
  if (!(error instanceof ApiError)) throw new Error('expected an ApiError');
  return error;
}

describe('demo server update', () => {
  it('shows the installed version, a newer release and a working host updater', async () => {
    const answer = await demoClient(41).admin.update.status();
    expect(answer.meta.demo).toBe(true);
    const st = answer.data;
    expect(st.enabled).toBe(true);
    expect(st.updater_installed).toBe(true);
    expect(st.installed_version).toBe(DEMO_INSTALLED_VERSION);
    expect(st.available?.version).toBe(DEMO_AVAILABLE_VERSION);
    expect(st.available?.notes).toContain('Demo data');
    expect(st.update_available).toBe(true);
    expect(st.can_request).toBe(true);
    expect(st.blocked_reason).toBeNull();
    expect(st.history.length).toBeGreaterThan(0);
    expect(Date.parse(st.checked_at ?? '')).toBeLessThanOrEqual(TEST_NOW);
  });

  it('plays an update through every step and installs the new version', async () => {
    let now = TEST_NOW;
    const client = demoClient(42, signedInJar(), () => now);
    const codes = async () => (await client.admin.overview()).data.alerts.map((alert) => alert.code);
    expect(await codes()).toContain('update_available');
    const job = (await client.admin.update.request({ version: DEMO_AVAILABLE_VERSION })).data;
    expect(job.state).toBe('requested');
    expect(job.from_version).toBe(DEMO_INSTALLED_VERSION);

    expect((await problemOf(client.admin.update.request({ version: DEMO_AVAILABLE_VERSION }))).status).toBe(409);

    const seen: string[] = [];
    for (const [state, at] of DEMO_UPDATE_STEPS) {
      now = TEST_NOW + at * SECOND;
      if (state === 'restarting') {
        // The server is replaced: the route answers 503, as the real one does.
        expect((await problemOf(client.admin.update.status())).status).toBe(503);
        seen.push(state);
        continue;
      }
      const st = (await client.admin.update.status()).data;
      seen.push(st.job?.state ?? '');
      if (state !== 'done') expect(st.blocked_reason).toBe('running');
    }
    expect(seen).toEqual(DEMO_UPDATE_STEPS.map(([state]) => state));

    const after = (await client.admin.update.status()).data;
    expect(after.installed_version).toBe(DEMO_AVAILABLE_VERSION);
    expect(after.update_available).toBe(false);
    expect(after.blocked_reason).toBe('no_release');
    expect(after.job?.state).toBe('done');
    expect(after.job?.backup).toMatch(/^v0\.9\.0-to-v0\.10\.0/);
    expect((await client.admin.health()).data.version).toBe(DEMO_AVAILABLE_VERSION);
    expect(await codes()).not.toContain('update_available');
  });

  it('accepts only the available or the installed version, like the server', async () => {
    const update = demoClient(43).admin.update;
    for (const version of ['v0.10.0', '0.10', '1.0.0-rc.1', '0.8.0', '']) {
      const problem = await problemOf(update.request({ version }));
      expect(problem.status).toBe(400);
    }
    // The installed version repairs the installation.
    expect((await update.request({ version: DEMO_INSTALLED_VERSION })).data.state).toBe('requested');
  });
});

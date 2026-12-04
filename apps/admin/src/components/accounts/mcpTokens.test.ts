import { describe, expect, it } from 'vitest';

import type { SessionInfo } from '@netpulse/api-client';

import { mcpCommand, tokenState, writeScopeBlock } from './mcpTokens';

describe('mcpCommand', () => {
  it.each([
    ['https://ops.example.org', 'https://ops.example.org/api/admin/v1/mcp'],
    ['https://ops.example.org/', 'https://ops.example.org/api/admin/v1/mcp'],
    ['http://localhost:3001//', 'http://localhost:3001/api/admin/v1/mcp'],
  ])('builds the command for %s', (adminUrl, endpoint) => {
    expect(mcpCommand(adminUrl, 'npo_abcd1234_secret')).toBe(
      `claude mcp add --transport http netpulse ${endpoint} --header "Authorization: Bearer npo_abcd1234_secret"`,
    );
  });
});

describe('tokenState', () => {
  const now = Date.UTC(2026, 11, 4);
  const token = {
    id: 't',
    name: 'Laptop',
    prefix: 'abcd1234',
    created_at: '2026-12-01T00:00:00Z',
    last_used_at: null,
    expires_at: '2026-12-31T00:00:00Z',
    revoked_at: null,
    scope: 'read' as const,
  };

  it.each([
    ['active', token],
    ['expired', { ...token, expires_at: '2026-12-04T00:00:00Z' }],
    ['revoked', { ...token, revoked_at: '2026-12-02T00:00:00Z' }],
    [
      'revoked',
      { ...token, expires_at: '2026-12-02T00:00:00Z', revoked_at: '2026-12-02T00:00:00Z' },
    ],
  ] as const)('is %s', (state, row) => {
    expect(tokenState(row, now)).toBe(state);
  });
});

describe('writeScopeBlock', () => {
  const session = (permissions: string[], mfa: boolean) =>
    ({ permissions, user: { mfa_enabled: mfa } }) as unknown as SessionInfo;

  it.each([
    ['an analyst', ['nodes.read', 'views.write'], true, 'role'],
    ['an operator without a second factor', ['nodes.read', 'nodes.write'], false, 'mfa'],
    ['an operator with a second factor', ['nodes.read', 'targets.review'], true, null],
    ['an administrator', ['settings.write'], true, null],
  ] as const)('blocks %s with %s', (_who, permissions, mfa, want) => {
    expect(writeScopeBlock(session([...permissions], mfa))).toBe(want);
  });
});

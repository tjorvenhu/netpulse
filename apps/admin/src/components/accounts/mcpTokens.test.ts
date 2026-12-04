import { describe, expect, it } from 'vitest';

import { mcpCommand, tokenState } from './mcpTokens';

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

import type { OperatorToken } from '@netpulse/api-client';

export type TokenState = 'active' | 'expired' | 'revoked';

export function tokenState(token: OperatorToken, now: number): TokenState {
  if (token.revoked_at) return 'revoked';
  if (Date.parse(token.expires_at) <= now) return 'expired';
  return 'active';
}

/** The command that adds the read-only MCP endpoint of this server to Claude Code. */
export function mcpCommand(adminUrl: string, token: string): string {
  const endpoint = `${adminUrl.replace(/\/+$/, '')}/api/admin/v1/mcp`;
  return `claude mcp add --transport http netpulse ${endpoint} --header "Authorization: Bearer ${token}"`;
}

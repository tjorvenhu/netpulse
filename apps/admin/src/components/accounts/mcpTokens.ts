import type { OperatorToken, SessionInfo } from '@netpulse/api-client';

export type TokenState = 'active' | 'expired' | 'revoked';

export function tokenState(token: OperatorToken, now: number): TokenState {
  if (token.revoked_at) return 'revoked';
  if (Date.parse(token.expires_at) <= now) return 'expired';
  return 'active';
}

/**
 * The write permissions a token of scope write can hold (auth.OperatorTokenWritePermissions on
 * the server): the ones its MCP tools need.
 */
export const TOKEN_WRITE_PERMISSIONS = [
  'discovery.sync',
  'nodes.write',
  'settings.write',
  'targets.review',
] as const;

/**
 * Why the session cannot create a token of scope write, or null when it can. The server checks
 * the same: a role with none of the permissions, or an account without a second factor.
 */
export function writeScopeBlock(session: SessionInfo): 'role' | 'mfa' | null {
  if (!TOKEN_WRITE_PERMISSIONS.some((permission) => session.permissions.includes(permission))) {
    return 'role';
  }
  if (!session.user.mfa_enabled) return 'mfa';
  return null;
}

/** The command that adds the MCP endpoint of this server to Claude Code. */
export function mcpCommand(adminUrl: string, token: string): string {
  const endpoint = `${adminUrl.replace(/\/+$/, '')}/api/admin/v1/mcp`;
  return `claude mcp add --transport http netpulse ${endpoint} --header "Authorization: Bearer ${token}"`;
}

import type { OrganizationMember, OrganizationRole } from '@netpulse/api-client';

/**
 * Role rules of organizations, as the server applies them (publicapi/account/organizations.go).
 * The page only hides what the server would refuse; the server decides.
 */
export type OrgRole = OrganizationRole;

const RANK: Record<string, number> = { owner: 3, admin: 2, member: 1 };

export function rank(role: string): number {
  return RANK[role] ?? 0;
}

/** Owner and admins: rename, public switch, invitations, members, tokens, retiring nodes. */
export function canManage(role: string): boolean {
  return rank(role) >= rank('admin');
}

/** Only members with a lower role than one's own can be removed, never oneself. */
export function canRemoveMember(actor: string, target: OrganizationMember): boolean {
  return canManage(actor) && !target.you && rank(target.role) < rank(actor);
}

/** The owner sets admin or member. Ownership itself moves with the transfer. */
export function canSetRole(actor: string, target: OrganizationMember): boolean {
  return actor === 'owner' && !target.you && target.role !== 'owner';
}

/** Only the owner invites admins. */
export function invitableRoles(actor: string): Array<'admin' | 'member'> {
  if (actor === 'owner') return ['member', 'admin'];
  if (canManage(actor)) return ['member'];
  return [];
}

/** Validity of a new enrollment token in days. The server allows up to 30, default 7. */
export const TOKEN_DAYS = [1, 7, 14, 30] as const;
export type TokenDays = (typeof TOKEN_DAYS)[number];
export const DEFAULT_TOKEN_DAYS: TokenDays = 7;

const DAY_MS = 86_400_000;

export function tokenExpiry(now: number, days: TokenDays): string {
  return new Date(now + days * DAY_MS).toISOString();
}

/** The limit of uses from the field: null for no limit, undefined for something invalid. */
export function parseMaxUses(text: string): number | null | undefined {
  const value = text.trim();
  if (value === '') return null;
  if (!/^\d+$/.test(value)) return undefined;
  const number = Number.parseInt(value, 10);
  return number >= 1 && number <= 1000 ? number : undefined;
}

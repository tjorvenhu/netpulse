/**
 * Organization shapes with their fixed vocabularies. The generated types (types-public.ts,
 * types-admin.ts) carry these fields as string; the server only ever sends the values below
 * (backend/internal/organizations, migrations 0001 and 0018).
 */

import type { NodeStatus, TrustLevel } from './types';
import type * as Admin from './types-admin';
import type * as Pub from './types-public';

export type OrganizationRole = 'owner' | 'admin' | 'member';
export type OrganizationStatus = 'active' | 'suspended';
export type OrganizationKind = 'platform' | 'community' | 'enterprise';
export type OrganizationTokenState = 'active' | 'expired' | 'exhausted' | 'revoked';

type Narrow<T, N> = Omit<T, keyof N> & N;

export type Organization = Narrow<
  Pub.Organization,
  { role: OrganizationRole; status: OrganizationStatus; kind: OrganizationKind }
>;
export type OrganizationMember = Narrow<Pub.OrganizationMember, { role: OrganizationRole }>;
export type OrganizationInvitation = Narrow<
  Pub.OrganizationInvitation,
  { role: Exclude<OrganizationRole, 'owner'> }
>;
export type OrganizationDetail = Organization & {
  members_list: OrganizationMember[];
  invitations: OrganizationInvitation[];
};
export type OrganizationNode = Narrow<
  Pub.OrganizationNode,
  { status: NodeStatus; trust_level: TrustLevel }
>;
export type OrganizationToken = Narrow<Pub.OrganizationToken, { state: OrganizationTokenState }>;
export type OrganizationTokenCreated = OrganizationToken & { token: string };
export type MyInvitation = Narrow<Pub.MyInvitation, { role: Exclude<OrganizationRole, 'owner'> }>;
export type PublicOrganization = Narrow<Pub.PublicOrganization, { kind: OrganizationKind }>;

export type AdminOrganization = Narrow<
  Admin.AdminOrganization,
  { status: OrganizationStatus; kind: OrganizationKind }
>;
export type AdminOrganizationMember = Narrow<
  Admin.AdminOrganizationMember,
  { role: OrganizationRole }
>;
export type AdminOrganizationNode = Narrow<
  Admin.AdminOrganizationNode,
  { status: NodeStatus; trust_level: TrustLevel }
>;
export type AdminOrganizationDetail = AdminOrganization & {
  members_list: AdminOrganizationMember[];
  nodes: AdminOrganizationNode[];
};

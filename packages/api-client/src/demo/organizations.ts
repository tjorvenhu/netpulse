/**
 * Demo handlers of organizations: the account routes (/me/organizations, invitations), the public
 * list and the moderation in the operations center. The rules follow
 * backend/internal/publicapi/account/organizations.go and backend/internal/adminapi/manage/
 * organizations.go: roles, limits and messages. Names and addresses are made up (example.org);
 * changes live in the memory of the world for as long as the demo runs.
 */

import type { AdminOrganization, AdminOrganizationDetail } from '../types-admin';
import type {
  MyInvitation,
  Organization,
  OrganizationDetail,
  OrganizationInvitation,
  OrganizationMember,
  OrganizationNode,
  OrganizationToken,
  OrganizationTokenCreated,
  PublicOrganization,
} from '../types-public';
import { DEMO_LOGIN_EMAIL } from './contract';
import {
  bodyObject,
  conflict,
  invalid,
  notFound,
  param,
  problem,
  stringField,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import { listReply, type ListSpec } from './lists';
import type { World } from './model';
import { DAY, iso, rngFor, type Rng } from './rng';

const PUBLIC = '/api/v1';
const ADMIN = '/api/admin/v1';

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const SLUG = /^[a-z0-9](?:[a-z0-9-]{1,38}[a-z0-9])$/;
const RESERVED = new Set([
  'admin',
  'api',
  'me',
  'new',
  'platform',
  'netpulse',
  'organizations',
  'settings',
  'support',
  'security',
  'abuse',
  'staff',
]);
const RANK: Record<string, number> = { owner: 3, admin: 2, member: 1 };
const KINDS = ['platform', 'community', 'enterprise'];
const MAX_OWNED = 5;
const MAX_MEMBERS = 200;
const MAX_TOKEN_DAYS = 30;
const DEFAULT_TOKEN_DAYS = 7;

interface Member {
  user_id: string;
  email: string;
  display_name: string;
  role: string;
  joined_at: string;
}

interface Invitation {
  id: string;
  email: string;
  role: string;
  invited_by: string | null;
  created_at: string;
  expires_at: string;
  state: 'open' | 'accepted' | 'declined' | 'revoked';
}

interface Token {
  id: string;
  label: string;
  max_uses: number | null;
  uses: number;
  expires_at: string;
  revoked_at: string | null;
  created_by: string | null;
  created_at: string;
}

interface DemoOrg {
  id: string;
  slug: string;
  name: string;
  kind: string;
  is_public: boolean;
  status: string;
  suspended_reason: string;
  created_at: string;
  updated_at: string;
  members: Member[];
  invitations: Invitation[];
  tokens: Token[];
  nodeIds: string[];
}

interface OrgState {
  rng: Rng;
  orgs: DemoOrg[];
  /** Node IDs retired through an organization in this session. */
  retired: Set<string>;
}

const states = new WeakMap<World, OrgState>();

function me(world: World): { id: string; name: string } {
  return { id: world.community.me.user_id, name: world.community.me.profile.display_name };
}

function build(world: World): OrgState {
  const rng = rngFor(world.seed, 'organizations');
  const start = world.dayStart;
  const self = me(world);
  const person = (name: string, role: string, days: number): Member => ({
    user_id: rng.uuid(),
    email: `${name.toLowerCase()}@example.org`,
    display_name: name,
    role,
    joined_at: iso(start - days * DAY),
  });
  const own = new Set(world.demoNodeIds);
  const free = world.nodes
    .filter((n) => n.ownership === 'community' && !own.has(n.id))
    .map((n) => n.id);
  const org = (
    o: Partial<DemoOrg> & Pick<DemoOrg, 'slug' | 'name' | 'members'>,
    days: number,
  ): DemoOrg => ({
    id: rng.uuid(),
    kind: 'community',
    is_public: false,
    status: 'active',
    suspended_reason: '',
    created_at: iso(start - days * DAY),
    updated_at: iso(start - Math.max(1, days - 10) * DAY),
    invitations: [],
    tokens: [],
    nodeIds: [],
    ...o,
  });
  const mesh = org(
    {
      slug: 'leipzig-mesh',
      name: 'Leipzig Mesh',
      is_public: true,
      members: [
        {
          user_id: self.id,
          email: DEMO_LOGIN_EMAIL,
          display_name: self.name,
          role: 'owner',
          joined_at: iso(start - 120 * DAY),
        },
        person('Ada', 'admin', 90),
        person('Bruno', 'member', 40),
      ],
      nodeIds: free.slice(0, 3),
    },
    120,
  );
  mesh.invitations.push({
    id: rng.uuid(),
    email: 'clara@example.org',
    role: 'member',
    invited_by: self.name,
    created_at: iso(start - 2 * DAY),
    expires_at: iso(start + 12 * DAY),
    state: 'open',
  });
  mesh.tokens.push({
    id: rng.uuid(),
    label: 'Club meeting',
    max_uses: 5,
    uses: 2,
    expires_at: iso(start + 4 * DAY),
    revoked_at: null,
    created_by: self.name,
    created_at: iso(start - 3 * DAY),
  });
  const campus = org(
    {
      slug: 'campus-probes',
      name: 'Campus Probes',
      kind: 'enterprise',
      members: [
        person('Dana', 'owner', 200),
        {
          user_id: self.id,
          email: DEMO_LOGIN_EMAIL,
          display_name: self.name,
          role: 'member',
          joined_at: iso(start - 30 * DAY),
        },
      ],
      nodeIds: free.slice(3, 5),
    },
    200,
  );
  const harbor = org(
    {
      slug: 'harbor-lab',
      name: 'Harbor Lab',
      is_public: true,
      members: [person('Emil', 'owner', 60)],
      nodeIds: free.slice(5, 6),
    },
    60,
  );
  harbor.invitations.push({
    id: rng.uuid(),
    email: DEMO_LOGIN_EMAIL,
    role: 'member',
    invited_by: 'Emil',
    created_at: iso(start - DAY),
    expires_at: iso(start + 13 * DAY),
    state: 'open',
  });
  const spam = org(
    {
      slug: 'free-vpn-deals',
      name: 'Free VPN Deals',
      status: 'suspended',
      suspended_reason: 'Advertising in the name.',
      members: [person('Fritz', 'owner', 5)],
    },
    5,
  );
  return { rng, orgs: [mesh, campus, harbor, spam], retired: new Set() };
}

function stateOf(world: World): OrgState {
  let current = states.get(world);
  if (!current) {
    current = build(world);
    states.set(world, current);
  }
  return current;
}

const isOpen = (i: Invitation, now: number) => i.state === 'open' && Date.parse(i.expires_at) > now;

function tokenState(t: Token, now: number): string {
  if (t.revoked_at) return 'revoked';
  if (Date.parse(t.expires_at) <= now) return 'expired';
  if (t.max_uses !== null && t.uses >= t.max_uses) return 'exhausted';
  return 'active';
}

function activeNodes(ctx: Ctx, org: DemoOrg): number {
  const state = stateOf(ctx.world);
  return org.nodeIds.filter((id) => {
    const node = ctx.world.nodes[ctx.world.nodeIndex.get(id) ?? -1];
    return node && !state.retired.has(id) && node.status !== 'retired' && node.status !== 'revoked';
  }).length;
}

function view(ctx: Ctx, org: DemoOrg, role: string): Organization {
  return {
    id: org.id,
    slug: org.slug,
    name: org.name,
    kind: org.kind,
    is_public: org.is_public,
    status: org.status,
    suspended_reason: org.suspended_reason,
    role,
    members: org.members.length,
    active_nodes: activeNodes(ctx, org),
    created_at: org.created_at,
  };
}

function invitationView(i: Invitation): OrganizationInvitation {
  return {
    id: i.id,
    email: i.email,
    role: i.role,
    invited_by: i.invited_by,
    created_at: i.created_at,
    expires_at: i.expires_at,
  };
}

function tokenView(t: Token, now: number): OrganizationToken {
  return {
    id: t.id,
    label: t.label,
    state: tokenState(t, now),
    max_uses: t.max_uses,
    uses: t.uses,
    expires_at: t.expires_at,
    revoked_at: t.revoked_at,
    created_by: t.created_by,
    created_at: t.created_at,
  };
}

/** The organization and the caller's role. A foreign organization is not found. */
function access(ctx: Ctx, need?: 'owner' | 'admin'): { org: DemoOrg; role: string } {
  const id = param(ctx, 'id');
  const self = me(ctx.world).id;
  const org = stateOf(ctx.world).orgs.find((o) => o.id === id);
  const role = org?.members.find((m) => m.user_id === self)?.role;
  if (!org || !role) throw notFound('Organization not found.');
  if (need && (RANK[role] ?? 0) < (RANK[need] ?? 0)) {
    throw problem(
      403,
      'forbidden',
      'Not allowed',
      need === 'owner'
        ? 'Only the owner of the organization can do this.'
        : 'Only the owner and the admins of the organization can do this.',
    );
  }
  return { org, role };
}

function active(org: DemoOrg): void {
  if (org.status !== 'active')
    throw conflict('The organization is suspended by the operators of this platform.');
}

function password(ctx: Ctx): void {
  const body = bodyObject(ctx);
  const value = typeof body.password === 'string' ? body.password : '';
  if (value.length < 8)
    throw validation([{ field: 'password', message: 'does not match' }], 'The password is wrong.');
}

function cleanName(value: unknown): string {
  const name = typeof value === 'string' ? value.split(/\s+/).filter(Boolean).join(' ') : '';
  if (name.length < 2 || name.length > 80) {
    throw validation(
      [{ field: 'name', message: 'must have 2 to 80 characters on one line' }],
      'The name is not valid.',
    );
  }
  return name;
}

function slugify(name: string): string {
  return name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 34)
    .replace(/-+$/, '');
}

// ---------------------------------------------------------------------------
// Account routes
// ---------------------------------------------------------------------------

function list(ctx: Ctx): Reply<Organization[]> {
  const self = me(ctx.world).id;
  const out = stateOf(ctx.world)
    .orgs.flatMap((org) => {
      const role = org.members.find((m) => m.user_id === self)?.role;
      return role ? [view(ctx, org, role)] : [];
    })
    .sort((a, b) => a.name.localeCompare(b.name));
  return { data: out };
}

function create(ctx: Ctx): Reply<Organization> {
  const body = bodyObject(ctx);
  const name = cleanName(body.name);
  const chosen = stringField(body, 'slug').toLowerCase();
  if (chosen !== '' && (!SLUG.test(chosen) || RESERVED.has(chosen) || chosen.includes('--'))) {
    throw invalid(
      'slug',
      'must have 3 to 40 lower case letters, digits or dashes, and must not be a reserved word',
    );
  }
  const state = stateOf(ctx.world);
  const self = me(ctx.world);
  const owned = state.orgs.filter((o) =>
    o.members.some((m) => m.user_id === self.id && m.role === 'owner'),
  ).length;
  if (owned >= MAX_OWNED) throw conflict(`An account can own at most ${MAX_OWNED} organizations.`);
  let slug = chosen || slugify(name);
  if (state.orgs.some((o) => o.slug === slug)) {
    if (chosen) throw conflict('This short name is taken. Choose another one.');
    slug = `${slug || 'org'}-${state.rng.uuid().slice(0, 5)}`;
  }
  if (!SLUG.test(slug) || RESERVED.has(slug))
    slug = `${slug || 'org'}-${state.rng.uuid().slice(0, 5)}`;
  const org: DemoOrg = {
    id: state.rng.uuid(),
    slug,
    name,
    kind: 'community',
    is_public: body.is_public === true,
    status: 'active',
    suspended_reason: '',
    created_at: iso(ctx.now),
    updated_at: iso(ctx.now),
    members: [
      {
        user_id: self.id,
        email: DEMO_LOGIN_EMAIL,
        display_name: self.name,
        role: 'owner',
        joined_at: iso(ctx.now),
      },
    ],
    invitations: [],
    tokens: [],
    nodeIds: [],
  };
  state.orgs.push(org);
  return { data: view(ctx, org, 'owner') };
}

function detail(ctx: Ctx): Reply<OrganizationDetail> {
  const { org, role } = access(ctx);
  const self = me(ctx.world).id;
  const members: OrganizationMember[] = [...org.members]
    .sort(
      (a, b) => (RANK[b.role] ?? 0) - (RANK[a.role] ?? 0) || a.joined_at.localeCompare(b.joined_at),
    )
    .map((m) => ({ ...m, you: m.user_id === self }));
  const invitations =
    (RANK[role] ?? 0) >= 2
      ? org.invitations.filter((i) => isOpen(i, ctx.now)).map(invitationView)
      : [];
  return { data: { ...view(ctx, org, role), members_list: members, invitations } };
}

function update(ctx: Ctx): Reply<Organization> {
  const { org, role } = access(ctx, 'admin');
  const body = bodyObject(ctx);
  if (body.name !== undefined && body.name !== null) org.name = cleanName(body.name);
  if (typeof body.is_public === 'boolean') org.is_public = body.is_public;
  org.updated_at = iso(ctx.now);
  return { data: view(ctx, org, role) };
}

function retireAll(ctx: Ctx, org: DemoOrg): void {
  const state = stateOf(ctx.world);
  for (const id of org.nodeIds) state.retired.add(id);
}

function remove(ctx: Ctx): Reply<undefined> {
  const { org } = access(ctx, 'owner');
  password(ctx);
  retireAll(ctx, org);
  const state = stateOf(ctx.world);
  state.orgs = state.orgs.filter((o) => o !== org);
  return { data: undefined };
}

function invite(ctx: Ctx): Reply<OrganizationInvitation> {
  const { org, role } = access(ctx, 'admin');
  active(org);
  const body = bodyObject(ctx);
  const email = stringField(body, 'email').toLowerCase();
  if (!EMAIL.test(email)) throw invalid('email', 'is not a valid email address');
  const wanted = stringField(body, 'role') || 'member';
  if (wanted !== 'member' && wanted !== 'admin') throw invalid('role', 'must be admin or member');
  if (wanted === 'admin' && role !== 'owner') {
    throw problem(403, 'forbidden', 'Not allowed', 'Only the owner can invite admins.');
  }
  if (org.members.some((m) => m.email === email))
    throw conflict('This address belongs to a member already.');
  const open = org.invitations.filter((i) => isOpen(i, ctx.now));
  if (org.members.length + open.length >= MAX_MEMBERS) {
    throw conflict(`An organization can have at most ${MAX_MEMBERS} members and open invitations.`);
  }
  for (const i of org.invitations) if (i.email === email && i.state === 'open') i.state = 'revoked';
  const self = me(ctx.world);
  const created: Invitation = {
    id: stateOf(ctx.world).rng.uuid(),
    email,
    role: wanted,
    invited_by: self.name,
    created_at: iso(ctx.now),
    expires_at: iso(ctx.now + 14 * DAY),
    state: 'open',
  };
  org.invitations.push(created);
  return { data: invitationView(created) };
}

function revokeInvitation(ctx: Ctx): Reply<undefined> {
  const { org } = access(ctx, 'admin');
  const found = org.invitations.find(
    (i) => i.id === param(ctx, 'invitation_id') && i.state === 'open',
  );
  if (!found) throw notFound('Invitation not found.');
  found.state = 'revoked';
  return { data: undefined };
}

function memberOf(ctx: Ctx, org: DemoOrg): Member {
  const found = org.members.find((m) => m.user_id === param(ctx, 'user_id'));
  if (!found) throw notFound('Member not found.');
  return found;
}

function setRole(ctx: Ctx): Reply<OrganizationMember> {
  const { org } = access(ctx, 'owner');
  const wanted = stringField(bodyObject(ctx), 'role');
  if (wanted !== 'admin' && wanted !== 'member') {
    throw invalid('role', 'must be admin or member; ownership moves with the transfer');
  }
  const target = memberOf(ctx, org);
  if (target.user_id === me(ctx.world).id)
    throw conflict('The owner keeps the role owner. Transfer the ownership instead.');
  target.role = wanted;
  return { data: { ...target, you: false } };
}

function removeMember(ctx: Ctx): Reply<undefined> {
  const { org, role } = access(ctx, 'admin');
  const target = memberOf(ctx, org);
  if (target.user_id === me(ctx.world).id) throw conflict('Use leave to remove yourself.');
  if ((RANK[target.role] ?? 0) >= (RANK[role] ?? 0)) {
    throw problem(
      403,
      'forbidden',
      'Not allowed',
      'You can only remove members with a lower role than yours.',
    );
  }
  org.members = org.members.filter((m) => m !== target);
  return { data: undefined };
}

function leave(ctx: Ctx): Reply<undefined> {
  const { org, role } = access(ctx);
  if (role === 'owner') {
    throw conflict(
      'The owner cannot leave. Transfer the ownership to another member first, or delete the organization.',
    );
  }
  const self = me(ctx.world).id;
  org.members = org.members.filter((m) => m.user_id !== self);
  return { data: undefined };
}

function transfer(ctx: Ctx): Reply<Organization> {
  const { org } = access(ctx, 'owner');
  const body = bodyObject(ctx);
  const self = me(ctx.world).id;
  const target = org.members.find(
    (m) => m.user_id === stringField(body, 'user_id') && m.user_id !== self,
  );
  password(ctx);
  if (!target) throw invalid('user_id', 'must be the ID of a member');
  const current = org.members.find((m) => m.user_id === self);
  if (current) current.role = 'admin';
  target.role = 'owner';
  return { data: view(ctx, org, 'admin') };
}

function nodes(ctx: Ctx): Reply<OrganizationNode[]> {
  const { org } = access(ctx);
  const state = stateOf(ctx.world);
  const out = org.nodeIds.flatMap((id) => {
    const n = ctx.world.nodes[ctx.world.nodeIndex.get(id) ?? -1];
    if (!n) return [];
    const node: OrganizationNode = {
      id: n.id,
      name: n.name,
      display_name: n.display_name,
      status: state.retired.has(n.id) ? 'retired' : n.status,
      trust_level: n.trust_level,
      country: n.country,
      city: n.city,
      asn: n.asn,
      as_name: n.as_name,
      network_type: n.network_type,
      agent_version: n.agent_version,
      registered_at: n.registered_at,
      last_heartbeat_at: n.last_heartbeat_at,
    };
    return [node];
  });
  return { data: out };
}

function retireNode(ctx: Ctx): Reply<undefined> {
  const { org } = access(ctx, 'admin');
  const id = param(ctx, 'node_id');
  const state = stateOf(ctx.world);
  if (!org.nodeIds.includes(id) || state.retired.has(id)) throw notFound('Node not found.');
  state.retired.add(id);
  return { data: undefined };
}

function tokens(ctx: Ctx): Reply<OrganizationToken[]> {
  const { org } = access(ctx, 'admin');
  return { data: [...org.tokens].reverse().map((t) => tokenView(t, ctx.now)) };
}

function createToken(ctx: Ctx): Reply<OrganizationTokenCreated> {
  const { org } = access(ctx, 'admin');
  active(org);
  const body = bodyObject(ctx);
  const label = stringField(body, 'label');
  if (label === '' || label.length > 80)
    throw invalid('label', 'must have 1 to 80 characters on one line');
  const maxUses = typeof body.max_uses === 'number' ? body.max_uses : null;
  if (maxUses !== null && (maxUses < 1 || maxUses > 1000 || !Number.isInteger(maxUses))) {
    throw invalid('max_uses', 'must be between 1 and 1000, or null for no limit');
  }
  let expires = ctx.now + DEFAULT_TOKEN_DAYS * DAY;
  if (typeof body.expires_at === 'string') {
    const at = Date.parse(body.expires_at);
    if (!Number.isFinite(at) || at <= ctx.now || at > ctx.now + MAX_TOKEN_DAYS * DAY) {
      throw invalid('expires_at', `must be in the future and at most ${MAX_TOKEN_DAYS} days ahead`);
    }
    expires = at;
  }
  const state = stateOf(ctx.world);
  const token: Token = {
    id: state.rng.uuid(),
    label,
    max_uses: maxUses,
    uses: 0,
    expires_at: iso(expires),
    revoked_at: null,
    created_by: me(ctx.world).name,
    created_at: iso(ctx.now),
  };
  org.tokens.push(token);
  // Marked as a demo token: it enrolls nothing anywhere.
  const secret = `demo_${state.rng.uuid().replace(/-/g, '')}`;
  return { data: { ...tokenView(token, ctx.now), token: secret } };
}

function revokeToken(ctx: Ctx): Reply<undefined> {
  const { org } = access(ctx, 'admin');
  const token = org.tokens.find((t) => t.id === param(ctx, 'token_id') && !t.revoked_at);
  if (!token) throw notFound('Enrollment token not found.');
  token.revoked_at = iso(ctx.now);
  return { data: undefined };
}

function myInvitations(ctx: Ctx): Reply<MyInvitation[]> {
  const self = me(ctx.world).id;
  const out = stateOf(ctx.world).orgs.flatMap((org) =>
    org.status !== 'active' || org.members.some((m) => m.user_id === self)
      ? []
      : org.invitations
          .filter((i) => i.email === DEMO_LOGIN_EMAIL && isOpen(i, ctx.now))
          .map((i) => ({
            id: i.id,
            organization: { id: org.id, name: org.name },
            role: i.role,
            invited_by: i.invited_by,
            created_at: i.created_at,
            expires_at: i.expires_at,
          })),
  );
  return { data: out };
}

function findInvitation(ctx: Ctx): { org: DemoOrg; invitation: Invitation } {
  for (const org of stateOf(ctx.world).orgs) {
    const invitation = org.invitations.find(
      (i) => i.id === param(ctx, 'id') && i.email === DEMO_LOGIN_EMAIL && isOpen(i, ctx.now),
    );
    if (invitation) return { org, invitation };
  }
  throw notFound('Invitation not found.');
}

function accept(ctx: Ctx): Reply<Organization> {
  const { org, invitation } = findInvitation(ctx);
  active(org);
  const self = me(ctx.world);
  if (org.members.some((m) => m.user_id === self.id)) throw conflict('You are a member already.');
  org.members.push({
    user_id: self.id,
    email: DEMO_LOGIN_EMAIL,
    display_name: self.name,
    role: invitation.role,
    joined_at: iso(ctx.now),
  });
  invitation.state = 'accepted';
  return { data: view(ctx, org, invitation.role) };
}

function decline(ctx: Ctx): Reply<undefined> {
  findInvitation(ctx).invitation.state = 'declined';
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Public
// ---------------------------------------------------------------------------

function publicView(ctx: Ctx, org: DemoOrg): PublicOrganization {
  return {
    slug: org.slug,
    name: org.name,
    kind: org.kind,
    active_nodes: activeNodes(ctx, org),
    since: org.created_at,
  };
}

const shown = (org: DemoOrg) => org.is_public && org.status === 'active';

function publicList(ctx: Ctx): Reply<PublicOrganization[]> {
  return {
    data: stateOf(ctx.world)
      .orgs.filter(shown)
      .sort((a, b) => a.name.localeCompare(b.name))
      .map((org) => publicView(ctx, org)),
  };
}

function publicGet(ctx: Ctx): Reply<PublicOrganization> {
  const org = stateOf(ctx.world).orgs.find(
    (o) => o.slug === param(ctx, 'slug').toLowerCase() && shown(o),
  );
  if (!org) throw notFound('Organization not found.');
  return { data: publicView(ctx, org) };
}

// ---------------------------------------------------------------------------
// Operations center
// ---------------------------------------------------------------------------

function adminView(ctx: Ctx, org: DemoOrg): AdminOrganization {
  const owner = org.members.find((m) => m.role === 'owner');
  return {
    id: org.id,
    slug: org.slug,
    name: org.name,
    kind: org.kind,
    is_public: org.is_public,
    status: org.status,
    suspended_reason: org.suspended_reason,
    owner: owner ? { id: owner.user_id, name: owner.email } : null,
    members: org.members.length,
    active_nodes: activeNodes(ctx, org),
    open_invitations: org.invitations.filter((i) => isOpen(i, ctx.now)).length,
    active_tokens: org.tokens.filter((t) => tokenState(t, ctx.now) === 'active').length,
    created_at: org.created_at,
    updated_at: org.updated_at,
  };
}

function adminFind(ctx: Ctx): DemoOrg {
  const org = stateOf(ctx.world).orgs.find((o) => o.id === param(ctx, 'id'));
  if (!org) throw notFound('Organization not found.');
  return org;
}

/** Sort whitelist of the admin organization list (adminapi/manage/organizations.go). */
export const ADMIN_ORG_SORT = ['name', 'slug', 'kind', 'status', 'members', 'active_nodes', 'created_at', 'updated_at'];

const ADMIN_ORG_LIST: ListSpec<AdminOrganization> = { sortable: ADMIN_ORG_SORT, defaultSort: '-created_at' };

function adminList(ctx: Ctx): Reply<AdminOrganization[]> {
  const term = (ctx.query.text('q') ?? '').toLowerCase();
  const statuses = ctx.query.list('status');
  const kinds = ctx.query.list('kind');
  const out = stateOf(ctx.world)
    .orgs.filter(
      (o) =>
        (!statuses || statuses.includes(o.status)) &&
        (!kinds || kinds.includes(o.kind)) &&
        (term === '' ||
          o.name.toLowerCase().includes(term) ||
          o.slug.includes(term) ||
          o.members.some((m) => m.role === 'owner' && m.email.includes(term))),
    )
    .map((o) => adminView(ctx, o));
  return listReply(out, ctx.query, ADMIN_ORG_LIST);
}

function adminDetail(ctx: Ctx): Reply<AdminOrganizationDetail> {
  const org = adminFind(ctx);
  const state = stateOf(ctx.world);
  return {
    data: {
      ...adminView(ctx, org),
      members_list: org.members.map((m) => ({ ...m })),
      nodes: org.nodeIds.flatMap((id) => {
        const n = ctx.world.nodes[ctx.world.nodeIndex.get(id) ?? -1];
        return n
          ? [
              {
                id: n.id,
                name: n.name,
                status: state.retired.has(n.id) ? 'retired' : n.status,
                trust_level: n.trust_level,
                country: n.country,
              },
            ]
          : [];
      }),
    },
  };
}

function adminUpdate(ctx: Ctx): Reply<AdminOrganization> {
  const org = adminFind(ctx);
  const body = bodyObject(ctx);
  const name = body.name !== undefined && body.name !== null ? cleanName(body.name) : org.name;
  const kind = typeof body.kind === 'string' ? body.kind : org.kind;
  if (!KINDS.includes(kind))
    throw invalid('kind', 'must be one of: platform, community, enterprise');
  const status = typeof body.status === 'string' ? body.status : org.status;
  if (status !== 'active' && status !== 'suspended')
    throw invalid('status', 'must be active or suspended');
  let reason =
    typeof body.suspended_reason === 'string' ? body.suspended_reason.trim() : org.suspended_reason;
  if (status === 'active') reason = '';
  else if (reason === '') throw invalid('suspended_reason', 'say why; the members see it');
  if (status === 'suspended' && org.status !== 'suspended') {
    for (const t of org.tokens) if (!t.revoked_at) t.revoked_at = iso(ctx.now);
  }
  Object.assign(org, {
    name,
    kind,
    status,
    suspended_reason: reason,
    is_public: typeof body.is_public === 'boolean' ? body.is_public : org.is_public,
    updated_at: iso(ctx.now),
  });
  return { data: adminView(ctx, org) };
}

function adminRemove(ctx: Ctx): Reply<undefined> {
  const org = adminFind(ctx);
  const reason = stringField(bodyObject(ctx), 'reason');
  if (reason.length < 3 || reason.length > 500)
    throw invalid('reason', 'must have 3 to 500 characters on one line');
  retireAll(ctx, org);
  const state = stateOf(ctx.world);
  state.orgs = state.orgs.filter((o) => o !== org);
  return { data: undefined };
}

export const ORGANIZATION_ROUTES: DemoRoute[] = [
  ['GET', `${PUBLIC}/me/organizations`, list],
  ['POST', `${PUBLIC}/me/organizations`, create],
  ['GET', `${PUBLIC}/me/organizations/:id`, detail],
  ['PATCH', `${PUBLIC}/me/organizations/:id`, update],
  ['DELETE', `${PUBLIC}/me/organizations/:id`, remove],
  ['POST', `${PUBLIC}/me/organizations/:id/invitations`, invite],
  ['DELETE', `${PUBLIC}/me/organizations/:id/invitations/:invitation_id`, revokeInvitation],
  ['PATCH', `${PUBLIC}/me/organizations/:id/members/:user_id`, setRole],
  ['DELETE', `${PUBLIC}/me/organizations/:id/members/:user_id`, removeMember],
  ['POST', `${PUBLIC}/me/organizations/:id/leave`, leave],
  ['POST', `${PUBLIC}/me/organizations/:id/transfer`, transfer],
  ['GET', `${PUBLIC}/me/organizations/:id/nodes`, nodes],
  ['DELETE', `${PUBLIC}/me/organizations/:id/nodes/:node_id`, retireNode],
  ['GET', `${PUBLIC}/me/organizations/:id/enrollment-tokens`, tokens],
  ['POST', `${PUBLIC}/me/organizations/:id/enrollment-tokens`, createToken],
  ['DELETE', `${PUBLIC}/me/organizations/:id/enrollment-tokens/:token_id`, revokeToken],
  ['GET', `${PUBLIC}/me/organization-invitations`, myInvitations],
  ['POST', `${PUBLIC}/me/organization-invitations/:id/accept`, accept],
  ['POST', `${PUBLIC}/me/organization-invitations/:id/decline`, decline],
  ['GET', `${PUBLIC}/organizations`, publicList],
  ['GET', `${PUBLIC}/organizations/:slug`, publicGet],
  ['GET', `${ADMIN}/organizations`, adminList],
  ['GET', `${ADMIN}/organizations/:id`, adminDetail],
  ['PATCH', `${ADMIN}/organizations/:id`, adminUpdate],
  ['DELETE', `${ADMIN}/organizations/:id`, adminRemove],
];

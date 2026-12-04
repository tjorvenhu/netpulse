# Organizations

A group of accounts that runs nodes together: a club, a university, a company. Implementation:
`backend/internal/publicapi/account/organizations.go` (account routes, public list),
`backend/internal/adminapi/manage/organizations.go` (operations center) and the shared rules in
`backend/internal/organizations`. Schema: `organizations`, `organization_members` (0001),
`organization_invitations` and the columns `is_public`, `status`, `suspended_reason`,
`created_by` (0018). Types in `packages/api-client/src/types-public.ts` and `types-admin.ts`.

## Roles

| Role | May |
|---|---|
| owner | everything below, plus: make members admins and back, invite admins, hand the ownership to a member (`transfer`, with the password; the old owner becomes admin), delete the organization (with the password) |
| admin | rename, choose whether the name is public, invite members, withdraw invitations, remove members (not admins, not the owner), create and revoke enrollment tokens, retire nodes of the organization |
| member | see the organization, its members (address and display name), its nodes; leave |

Each organization has exactly one owner (unique index). The owner cannot leave: hand the
ownership over first, or delete the organization. A foreign organization answers `404`, a missing
role `403`.

## Account routes (`/api/v1`, signed in)

| Route | Body | Answer |
|---|---|---|
| GET `/me/organizations` | | `Organization[]` with the own `role`, member count and nodes in service |
| POST `/me/organizations` | `{name, slug?, is_public?}` | `201 Organization`. Without `slug` one is made from the name |
| GET `/me/organizations/{id}` | | `OrganizationDetail`: `members_list`, and `invitations` for owner and admins |
| PATCH `/me/organizations/{id}` | `{name?, is_public?}` | `Organization` (owner, admin) |
| DELETE `/me/organizations/{id}` | `{password}` | `204` (owner) |
| POST `/me/organizations/{id}/invitations` | `{email, role?}` | `201 OrganizationInvitation` (owner, admin; admins invite members only) |
| DELETE `/me/organizations/{id}/invitations/{invitation_id}` | | `204` |
| PATCH `/me/organizations/{id}/members/{user_id}` | `{role: admin or member}` | `OrganizationMember` (owner) |
| DELETE `/me/organizations/{id}/members/{user_id}` | | `204` (only members with a lower role) |
| POST `/me/organizations/{id}/leave` | | `204` (not the owner) |
| POST `/me/organizations/{id}/transfer` | `{user_id, password}` | `Organization` (owner) |
| GET `/me/organizations/{id}/nodes` | | `OrganizationNode[]`, without addresses and exact position |
| DELETE `/me/organizations/{id}/nodes/{node_id}` | | `204`, the node is retired (owner, admin) |
| GET `/me/organizations/{id}/enrollment-tokens` | | `OrganizationToken[]` (owner, admin) |
| POST `/me/organizations/{id}/enrollment-tokens` | `{label, max_uses?, expires_at?}` | `201 OrganizationTokenCreated`, the secret `token` appears only here |
| DELETE `/me/organizations/{id}/enrollment-tokens/{token_id}` | | `204` |
| GET `/me/organization-invitations` | | `MyInvitation[]`: open invitations to the own address |
| POST `/me/organization-invitations/{id}/accept` | | `Organization` |
| POST `/me/organization-invitations/{id}/decline` | | `204` |

## Invitations

- An invitation goes to an email address, by mail through the configured mailer. The mail names
  the organization, the role and who invited, and links to `/account/organizations` on the
  website. It carries no token: the invited person signs in (or registers) with that address and
  accepts there. An invitation therefore works only for the account with that address.
- Valid 14 days. A new invitation to the same address replaces the open one. An address that
  belongs to a member is refused (`409`).
- At most 200 members and open invitations together, 50 open invitations, 20 invitations per hour
  and account.

## Enrollment tokens and nodes

- A token of an organization has no personal owner (`owner_user_id` empty) and the organization
  set. `ownership` follows the kind of the organization (`community`, or `enterprise` and
  `platform` when the operations center set that kind). `auto_approve` is always off: nodes
  enrolled with it start `pending`, like publicly enrolled ones. Trust is not granted by a member.
- Expiry 7 days by default, at most 30. `max_uses` 1 to 1000 or no limit. At most 20 active tokens
  per organization, 20 new tokens per hour and account.
- Nodes enrolled with the token belong to the organization and stay when a member leaves.
  Members see them; owner and admins retire them.
- Deleting the organization retires its nodes in service (identity revoked, `revoked` command),
  detaches all its nodes and clears the texts of the nodes without a personal owner. Tokens,
  members and invitations go with the row.

## Limits

An account owns at most 5 organizations and belongs to at most 50. 10 new organizations per hour.
Name 2 to 80 characters on one line. Short name (`slug`) 3 to 40 lower case letters, digits and
dashes, not starting or ending with a dash, no reserved words (`admin`, `api`, `netpulse`, ...).

## Public list

`GET /api/v1/organizations` and `/organizations/{slug}` show only organizations with
`is_public = true` and `status = active`: short name, name, kind, the number of nodes in service
that are not pending and not hidden from public views, and the creation date. Never members,
addresses or node identities. `TestPrivacyScan` checks that the name of a private organization
never appears in a public answer.

## Operations center (`/api/admin/v1`)

| Route | Permission | |
|---|---|---|
| GET `/organizations?q=&status=&kind=` | `community.read` | search in name, short name and owner address, newest first, cursor |
| GET `/organizations/{id}` | `community.read` | members with addresses and roles, nodes |
| PATCH `/organizations/{id}` | `community.write` | `{name?, kind?, is_public?, status?, suspended_reason?}` |
| DELETE `/organizations/{id}` | `community.write` | `{reason}`, retires the nodes like the owner's deletion |

A suspension needs a reason, which the members see. It revokes the open enrollment tokens and
hides the name from the public list. A suspended organization cannot create tokens or
invitations, and its invitations cannot be accepted. Reinstating clears the reason.

## Account deletion and export

- `DELETE /api/v1/me` refuses (`409`) while the account owns an organization with other members.
  Organizations in which the account is the only member are deleted with it, open invitations to
  its address are removed, and audit entries of organizations that name the address get
  "deleted user".
- `GET /api/v1/me/export` lists the memberships.

## Audit

`organization.create`, `.update`, `.delete`, `.invite`, `.invitation_revoke`,
`.invitation_accept`, `.invitation_decline`, `.member_role`, `.member_remove`, `.leave`,
`.transfer`, `.node_retire`, and from the operations center `.moderate`, `.suspend`,
`.reinstate`, `.delete` (with `by: operations`). Token creation and revocation write
`enrollment_token.create` and `.revoke` with the organization.

## Demo mode

The demo transport serves all routes from memory with made-up organizations (`example.org`
addresses). Tokens it creates start with `demo_` and enroll nothing.

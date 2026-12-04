-- Passkeys (WebAuthn) and organizations.
-- See docs/api/authentication.md (passkeys) and docs/api/organizations.md.

-- ---------------------------------------------------------------------------
-- Passkeys
-- ---------------------------------------------------------------------------

-- webauthn_credentials (0001) holds the credential id, the COSE public key,
-- the signature counter and the transports. A passkey also needs the relying
-- party it was made for (the website and the operations center can sit on
-- domains that share no registrable suffix), the flags the library compares
-- at every login, and what the authenticator said about itself.
ALTER TABLE webauthn_credentials
  ADD COLUMN rp_id              text NOT NULL DEFAULT '',
  ADD COLUMN aaguid             bytea,
  ADD COLUMN attestation_type   text NOT NULL DEFAULT '',
  ADD COLUMN attestation_format text NOT NULL DEFAULT '',
  ADD COLUMN attachment         text NOT NULL DEFAULT '',
  ADD COLUMN user_present       boolean NOT NULL DEFAULT false,
  ADD COLUMN user_verified      boolean NOT NULL DEFAULT false,
  ADD COLUMN backup_eligible    boolean NOT NULL DEFAULT false,
  ADD COLUMN backup_state       boolean NOT NULL DEFAULT false,
  -- Set when an assertion came with a signature counter that did not grow:
  -- a sign of a cloned authenticator. Logins with the passkey are refused
  -- from then on.
  ADD COLUMN clone_warning_at   timestamptz;
CREATE INDEX webauthn_credentials_user_idx ON webauthn_credentials (user_id, created_at);

-- One row per started ceremony. The library's session data stays on the
-- server, the browser only gets the row id. A row is used once (used_at) and
-- only until expires_at.
CREATE TABLE webauthn_challenges (
  id          uuid PRIMARY KEY,
  purpose     text NOT NULL CHECK (purpose IN ('register','login','mfa')),
  scope       text NOT NULL CHECK (scope IN ('web','admin')),
  user_id     uuid REFERENCES users(id) ON DELETE CASCADE,
  session_id  uuid REFERENCES sessions(id) ON DELETE CASCADE,
  data        jsonb NOT NULL,
  created_at  timestamptz NOT NULL,
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz
);
CREATE INDEX webauthn_challenges_expires_idx ON webauthn_challenges (expires_at);

-- ---------------------------------------------------------------------------
-- Organizations
-- ---------------------------------------------------------------------------

-- is_public: the name may appear on public pages. Off unless the
-- organization opts in. status: the operations center can suspend an
-- organization (no new tokens, invitations or public name while suspended).
ALTER TABLE organizations
  ADD COLUMN is_public        boolean NOT NULL DEFAULT false,
  ADD COLUMN status           text NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended')),
  ADD COLUMN suspended_reason text NOT NULL DEFAULT '',
  ADD COLUMN created_by       uuid REFERENCES users(id) ON DELETE SET NULL;

-- Exactly one owner per organization.
CREATE UNIQUE INDEX organization_members_owner_idx ON organization_members (organization_id) WHERE role = 'owner';
CREATE INDEX organization_members_user_idx ON organization_members (user_id);

-- Invitations by email address. The invited person accepts while signed in
-- with that address. At most one open invitation per address and
-- organization.
CREATE TABLE organization_invitations (
  id              uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  email           citext NOT NULL,
  role            text NOT NULL DEFAULT 'member' CHECK (role IN ('admin','member')),
  invited_by      uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at      timestamptz NOT NULL,
  expires_at      timestamptz NOT NULL,
  accepted_at     timestamptz,
  declined_at     timestamptz,
  revoked_at      timestamptz
);
CREATE UNIQUE INDEX organization_invitations_open_idx ON organization_invitations (organization_id, email)
  WHERE accepted_at IS NULL AND declined_at IS NULL AND revoked_at IS NULL;
CREATE INDEX organization_invitations_email_idx ON organization_invitations (email);

CREATE INDEX nodes_organization_idx ON nodes (organization_id) WHERE organization_id IS NOT NULL;
CREATE INDEX enrollment_tokens_organization_idx ON enrollment_tokens (organization_id) WHERE organization_id IS NOT NULL;

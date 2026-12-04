-- Additions for authentication and the HTTP APIs (internal/auth, publicapi, adminapi).

-- Forced password change (bootstrap administrator, accounts created by an administrator).
ALTER TABLE users ADD COLUMN must_change_password boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN password_changed_at timestamptz;
-- Last accepted TOTP time step, so that a code cannot be used twice.
ALTER TABLE users ADD COLUMN totp_last_step bigint NOT NULL DEFAULT 0;

-- Default sort of the admin node list (keyset pagination).
CREATE INDEX nodes_registered_idx ON nodes (registered_at DESC, id DESC);
-- Session cleanup and listing.
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

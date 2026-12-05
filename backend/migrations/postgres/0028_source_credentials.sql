-- Credentials and connection settings of external data sources, set in the
-- operations center (PUT /api/admin/v1/discovery/sources/{id}/credentials/{key}).
-- A row here wins over the environment variable of the same slot
-- (NETPULSE_PEERINGDB_API_KEY, NETPULSE_CLOUDFLARE_RADAR_TOKEN,
-- NETPULSE_HETZNER_API_TOKEN, NETPULSE_ROUTEVIEWS_COLLECTORS); without a row
-- the variable applies. The slots themselves are defined in code
-- (backend/internal/sourcecreds), so there is no foreign key to
-- external_sources: the routeviews row only exists once routing ran.
--
-- value_enc is AES-256-GCM under a key derived from NETPULSE_SECRET_KEY
-- (purpose "source-credential"), bound to id as additional data, so a value
-- moved to another slot does not decrypt. The plaintext is never stored, never
-- logged and never returned by the API. The rekey command re-seals the column.
CREATE TABLE source_credentials (
  id         text PRIMARY KEY,                  -- '<source_id>/<key>', the additional data of value_enc
  source_id  text NOT NULL,
  key        text NOT NULL,
  value_enc  bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
  CHECK (id = source_id || '/' || key)
);

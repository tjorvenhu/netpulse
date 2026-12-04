-- Indexes for the cleanup job (internal/cleanup, docs/architecture/data-retention.md). Every
-- rule of the job deletes rows older than a cutoff in batches; without these indexes each batch
-- would read the whole table.

CREATE INDEX IF NOT EXISTS sessions_expires_idx ON sessions (expires_at);
CREATE INDEX IF NOT EXISTS sessions_revoked_idx ON sessions (revoked_at) WHERE revoked_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS user_tokens_expires_idx ON user_tokens (expires_at);
CREATE INDEX IF NOT EXISTS node_networks_observed_idx ON node_networks (observed_at);
CREATE INDEX IF NOT EXISTS node_locations_observed_idx ON node_locations (observed_at);
CREATE INDEX IF NOT EXISTS node_claims_expires_idx ON node_claims (expires_at);
CREATE INDEX IF NOT EXISTS source_sync_runs_started_idx ON source_sync_runs (started_at);
CREATE INDEX IF NOT EXISTS notification_deliveries_created_idx ON notification_deliveries (created_at);
CREATE INDEX IF NOT EXISTS measurement_jobs_done_idx ON measurement_jobs ((COALESCE(completed_at, not_after)))
  WHERE status IN ('completed', 'failed', 'expired', 'cancelled');
CREATE INDEX IF NOT EXISTS nodes_retired_idx ON nodes ((COALESCE(retired_at, status_changed_at)))
  WHERE status IN ('retired', 'revoked');

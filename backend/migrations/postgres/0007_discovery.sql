-- Discovery connectors (backend/internal/discovery).

-- Upserts look entities up by external id: external_ids @> '{"peeringdb_ix": 26}'.
CREATE INDEX infrastructure_entities_external_ids_idx
  ON infrastructure_entities USING gin (external_ids jsonb_path_ops);

-- Hash of the last imported value per column, e.g. {"name": "3f2a...", "country": "9c1b..."}.
-- An import only overwrites a column whose current value still has that hash,
-- so values an administrator changed are kept. infrastructure_entities keep the
-- same map under attributes->'_import'.
ALTER TABLE autonomous_systems ADD COLUMN import_state jsonb NOT NULL DEFAULT '{}';

-- Proposals of one source are listed and deduplicated by their source reference.
CREATE INDEX targets_source_idx ON targets (source_id, source_ref) WHERE source_id IS NOT NULL;

-- Notification engine (backend/internal/notify): cooldown lookups per rule and
-- the burst guard per channel read the most recent deliveries.
CREATE INDEX notification_deliveries_rule_idx ON notification_deliveries (rule_id, created_at DESC);
CREATE INDEX notification_deliveries_channel_idx ON notification_deliveries (channel_id, created_at DESC);

-- The notification poller reads incidents and timeline rows that changed since its cursor.
CREATE INDEX incidents_updated_idx ON incidents (updated_at);
CREATE INDEX incident_events_at_idx ON incident_events (at);

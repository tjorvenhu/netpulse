-- Additions for the target registry and the scheduler. Additive only.

-- The destination port of an assignment, decided by the scheduler from the
-- measurement type, the merged params and the target's approved port list
-- (see docs/architecture/scheduler.md). 0 means "no port" (ICMP). The agent
-- API copies it into protocol.Target.Port of the task.
ALTER TABLE measurement_assignments ADD COLUMN port integer NOT NULL DEFAULT 0;

CREATE INDEX measurement_assignments_plan_idx ON measurement_assignments (plan_id) WHERE active;

-- The same for one-off jobs: the agent API copies it into
-- protocol.Target.Port of the job.
ALTER TABLE measurement_jobs ADD COLUMN port integer NOT NULL DEFAULT 0;

-- Diagnostics count the open jobs of a target before they add more.
CREATE INDEX measurement_jobs_target_open_idx ON measurement_jobs (target_id)
  WHERE status IN ('queued','leased');

-- Bookkeeping of the built-in catalog (providers, entities, targets, plans).
-- `applied` is the catalog entry as it was last written to the row. The
-- loader compares it field by field with the row: a field the administrator
-- changed since then is never overwritten by a newer catalog version.
CREATE TABLE registry_catalog_state (
  kind        text NOT NULL CHECK (kind IN ('provider','entity','target','plan')),
  slug        text NOT NULL,
  row_id      uuid NOT NULL,
  hash        text NOT NULL,                    -- sha256 of the canonical catalog entry
  applied     jsonb NOT NULL DEFAULT '{}',
  applied_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (kind, slug)
);

-- Diagnostic campaigns are looked up by incident (idempotency per incident
-- and target).
CREATE INDEX measurement_campaigns_incident_idx ON measurement_campaigns (incident_id)
  WHERE incident_id IS NOT NULL;

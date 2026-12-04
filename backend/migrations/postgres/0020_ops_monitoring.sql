-- Platform problems with a beginning and an end (internal/observability/problems). A problem
-- that the platform finds about itself is open from the moment it is raised until its condition
-- ends or an operator ends it. The row decides who announces it: of several server processes
-- the one whose insert of the open row succeeds sends platform.problem, the one whose update
-- closes it sends platform.problem.resolved. Additive only.
--
-- kind                subject             opened when
-- instance_silent     instance name       a server process stopped writing component_health
-- mass_offline        ''                  many nodes went offline together (node monitor)
-- trust_mass_stop     ''                  the trust engine held automatic quarantines back
--
-- resolution: recovered (the condition ended), retired (an operator retired the silent
-- process), expired (closed after a time limit without the condition ending; the details say
-- what was left).
CREATE TABLE platform_problems (
  id          uuid PRIMARY KEY,
  kind        text NOT NULL CHECK (kind IN ('instance_silent','mass_offline','trust_mass_stop')),
  subject     text NOT NULL DEFAULT '',
  opened_at   timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  resolved_at timestamptz,
  resolution  text CHECK (resolution IN ('recovered','retired','expired')),
  details     jsonb NOT NULL DEFAULT '{}',
  CHECK ((resolved_at IS NULL) = (resolution IS NULL)),
  CHECK (resolved_at IS NULL OR resolved_at >= opened_at)
);
CREATE UNIQUE INDEX platform_problems_open_idx ON platform_problems (kind, subject) WHERE resolved_at IS NULL;
CREATE INDEX platform_problems_opened_idx ON platform_problems (opened_at);

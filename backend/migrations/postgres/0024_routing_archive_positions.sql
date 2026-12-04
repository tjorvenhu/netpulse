-- Read position of the routing archive reader (internal/routing, RouteViews
-- UPDATES files), so that a restart or a new leader continues after the last
-- file instead of reading only the newest one. One row per source and
-- collector. last_file is the name of the newest file that was handled (read,
-- failed for good or skipped to catch up). It only moves forward. Rows of
-- collectors that are no longer configured stay and are used again when the
-- collector comes back.
CREATE TABLE routing_archive_positions (
  source     text NOT NULL,                    -- routeviews
  collector  text NOT NULL,                    -- archive directory name, for example route-views2
  last_file  text NOT NULL,                    -- updates.YYYYMMDD.HHMM.bz2
  file_start timestamptz NOT NULL,             -- start of the 15-minute period of last_file
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (source, collector)
);

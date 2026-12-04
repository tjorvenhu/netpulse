-- Saved views of website accounts (/api/v1/me/saved-views).
--
-- The views of the operations center stay in saved_views (0001), where an
-- operator can share a view with the others. These belong to one account
-- only and are never shared or shown to anyone else. A view stores the query
-- parameters of the tool it belongs to (scope) as a JSON object; the API
-- checks the keys per scope, caps the size of the query at 8 KiB and the
-- number of views at 50 per account. The rows go with the account
-- (ON DELETE CASCADE) and are part of the account export.
CREATE TABLE user_saved_views (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  scope       text NOT NULL CHECK (scope IN ('explore')),
  name        text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
  query       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(query) = 'object'),
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

-- One name per account and scope, compared without case.
CREATE UNIQUE INDEX user_saved_views_name_uniq ON user_saved_views (user_id, scope, lower(name));
CREATE INDEX user_saved_views_user_created_idx ON user_saved_views (user_id, created_at DESC, id DESC);

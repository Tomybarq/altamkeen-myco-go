-- 0001: extensions, helper functions, migration bookkeeping
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS btree_gist;
-- pg_partman is not a trusted extension: it is installed by database/bootstrap/00_roles.sql (superuser).
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_partman') THEN
    RAISE EXCEPTION 'pg_partman missing: run database/bootstrap/00_roles.sql first';
  END IF;
END $$;

CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END $$;

-- Current association for RLS. Set per transaction by the app:
--   SELECT set_config('app.association_id', $1, true);
-- Unset => NULL => no rows (fail closed).
CREATE OR REPLACE FUNCTION app_current_association() RETURNS bigint
LANGUAGE sql STABLE PARALLEL SAFE AS $$
  SELECT NULLIF(current_setting('app.association_id', true), '')::bigint
$$;

CREATE TABLE goisan_migrations (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  version     bigint      NOT NULL UNIQUE,
  name        text        NOT NULL,
  batch       integer     NOT NULL CHECK (batch > 0),
  applied_at  timestamptz NOT NULL DEFAULT now()
);

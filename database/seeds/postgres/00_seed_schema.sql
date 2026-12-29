-- Seed toolkit (bench/dev only). Run as app_migrator (table owner => RLS does not apply).
-- Usage: psql -v bonds=10000000 -v donors_per_assoc=40000 -f 00_seed_schema.sql
-- Everything is DETERMINISTIC: the same parameters always produce byte-identical data,
-- and pgbench scripts recompute association/donor of any bond id with the same formulas.
DROP SCHEMA IF EXISTS seed CASCADE;
CREATE SCHEMA seed;

CREATE TABLE seed.config (
  bonds             bigint      NOT NULL,
  associations      int         NOT NULL DEFAULT 50,
  donors_per_assoc  int         NOT NULL,
  causes_per_assoc  int         NOT NULL DEFAULT 20,
  marketers_per_assoc int       NOT NULL DEFAULT 4,
  start_at          timestamptz NOT NULL DEFAULT '2024-01-01 00:00:00+00',
  end_at            timestamptz NOT NULL DEFAULT '2026-12-27 00:00:00+00',
  chunk             int         NOT NULL DEFAULT 250000
);
INSERT INTO seed.config (bonds, donors_per_assoc) VALUES (:bonds, :donors_per_assoc);

-- Pseudo-random in [0, 1000002], integer-only (identical in pgbench/ClickHouse).
CREATE FUNCTION seed.h(n bigint, mult bigint) RETURNS bigint
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT (n * mult) % 1000003 $$;

-- Association of a bond: skewed (assoc 1 ~14% of bonds, assoc 50 ~1%).
CREATE FUNCTION seed.bond_assoc(bond_id bigint) RETURNS int
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
  SELECT (1 + ((seed.h(bond_id, 2654435761) % 1000) * (seed.h(bond_id, 2654435761) % 1000)) / 20000)::int $$;

CREATE FUNCTION seed.pick(arr text[], n bigint) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT arr[1 + (n % array_length(arr, 1))::int] $$;

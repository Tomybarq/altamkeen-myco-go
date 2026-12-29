-- Bench-only additions (NEVER in production). Run as superuser after 00_roles.sql, in the altamkeen DB.
-- bench_export: lets ClickHouse pull the generated data with the postgresql() table function.
CREATE ROLE bench_export LOGIN BYPASSRLS PASSWORD 'bench_export';
GRANT USAGE ON SCHEMA public TO bench_export;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO bench_export;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;

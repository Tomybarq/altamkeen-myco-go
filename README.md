# Altamkeen-MyCo-go: بوابة بيت التمكين التجارية

Laravel ergonomics, Go runtime. Database-first delivery.

| Gate | Status |
|---|---|
| A: design + OLTP schema | Approved (Section 1 v2) |
| B: ClickHouse schema | Approved (Section 2; 4 open points confirmed) |
| C: ingest pipeline + DB design v1 freeze | Approved, DB design v1 FROZEN |
| D: migrations, seeders, 10M-row benchmarks | Ready to run (Section 4): `scripts/gate-d.ps1` |

- `docs/01-design-and-gate-a-draft.md`: architecture decisions (approved)
- `docs/02-oltp-schema-v2.ar.md`: Section 1 v2 (donations domain)
- `docs/03-olap-schema.ar.md`: Section 2 (ClickHouse 24)
- `docs/DB-DESIGN-v1-FROZEN.md`: freeze scope and change rules
- `docs/05-gate-d-data-and-benchmark.ar.md`: Section 4 (deterministic 10M generator, ClickHouse load, benchmark targets)
- `scripts/gate-d.ps1`: one command for Gate D (Docker only); `scripts/migrate-ch.ps1`
- `database/seeds/`: Postgres generator + ClickHouse load/verify; `bench/`: pgbench scripts + ClickHouse query files
- `deploy/bench/`: Postgres 16 + pg_partman image, ClickHouse 24.8 compose, bench profile
- `docs/04-ingest-pipeline.ar.md`: Section 3 (CDC, events ingester, batch ETL, SLAs, runbooks, PDPL)
- `database/migrations/clickhouse/`: 0001 to 0009, up/down (0008 = CDC staging, 0009 = dashboard rollups)
- `database/clickhouse/query_catalog.sql`: Q1 to Q11 + reconciliation R1
- `database/bootstrap/00_roles.sql`: roles, database, pg_partman (superuser, once)
- `database/migrations/postgres/`: 0001 to 0017, up/down (0016 = CDC support + publication; 0017 = `auth_find_association()` for login, ADR-0006)
- Web login (ADR-0006): `GET/POST /login` (association code + email + password; empty code = platform operator), `POST /logout`. The association comes from the session, never from the URL: another association's id answers 404, `assoc_viewer` and platform operators get 403 on writes. Needs `OLTP_DSN` and Redis; `PLATFORM_DSN` (role app_platform) is optional and enables operator logins to be audited. Over plain HTTP locally set `APP_ENV=local` so cookies are not marked Secure.
- `deploy/`: postgres CDC conf, Kafka topics, Connect configs (Debezium, ClickHouse sink), CH pipeline users, Prometheus alerts
- `contracts/events/`: outbox event JSON Schemas v1
- `scripts/migrate-pg.ps1`: applies migrations in order with psql

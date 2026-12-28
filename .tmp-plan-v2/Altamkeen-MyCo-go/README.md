# Altamkeen-MyCo-go: بوابة بيت التمكين التجارية

Laravel ergonomics, Go runtime. Database-first delivery.

| Gate | Status |
|---|---|
| A: design + OLTP schema | Approved with amendments; Section 1 v2 here, pending re-review |
| B: ClickHouse schema | Next |
| C: ingest pipeline | Pending |
| D: migrations, seeders, 10M-row benchmarks | Pending |

- `docs/01-design-and-gate-a-draft.md`: architecture decisions (approved)
- `docs/02-oltp-schema-v2.ar.md`: Section 1 v2 (donations domain)
- `database/bootstrap/00_roles.sql`: roles, database, pg_partman (superuser, once)
- `database/migrations/postgres/`: 0001 to 0015, up/down
- `scripts/migrate-pg.ps1`: applies migrations in order with psql

# ADR-0005: Preview application routes, goisan CLI, embedded migrations and CI

- Status: Accepted (local preview); revisit before go-live
- Date: 2026-12-29
- Relates to: ADR-0001 (Gate D conditions), ADR-0003 (OLTP tenant layer), ADR-0004 (analytics cache)

## Context

Section 6 adds the first user-facing slice: dashboards served from ClickHouse
(through the Redis read-through cache) and bond pages served from Postgres
under RLS. Section 7 adds the CLI, the production image and CI. Three facts
shape the decisions below:

1. There is no authentication or tenant resolution from a session yet. The
   association id comes from the URL.
2. The repository held two copies of the migrations: the pre-freeze drafts in
   database/migrations/*.sql and database/clickhouse/*.sql (15 + 5 files, and
   0012 differs), and the frozen design v1 sets in
   database/migrations/postgres (0001 to 0016) and
   database/migrations/clickhouse (0001 to 0009). database.FS embedded the drafts.
3. The developer .env may point DATABASE_URL at the hosted Supabase project,
   which is write-banned.

## Decisions

### Routes (preview only)

| Method | Path | Store | Name |
|---|---|---|---|
| GET | /associations/{association}/dashboard | ClickHouse (+ Redis) | dashboard.association |
| GET | /platform/dashboard | ClickHouse (+ Redis) | dashboard.platform |
| GET | /associations/{association}/bonds | Postgres, keyset, 25 per page | bonds.index |
| GET | /associations/{association}/bonds/new | none | bonds.create |
| POST | /associations/{association}/bonds | Postgres, one tenant tx | bonds.store |
| GET | /associations/{association}/bonds/{bond} | Postgres | bonds.show |
| POST | /associations/{association}/bonds/{bond}/pay | Postgres, one tenant tx | bonds.pay |

- All routes are mounted only when APP_ENV is not production, because they
  carry no authentication. This is a hard gate, not a default.
- POST routes sit behind the existing CSRF middleware (a missing token gives 419).
- app/http/bonds depends only on contracts.BondRepository and
  contracts.LabelDirectory; it never imports analytics, so a slow dashboard can
  never slow a payment. The boundary test keeps dashboard packages away from
  Postgres.
- A bond from another association is a 404 (RLS returns no row), never a 403,
  so ids do not leak across tenants.
- Pay records provider manual with a unique reference. A second pay on a paid
  bond returns 409 (ErrBondState) and writes nothing.

### Environment

| Variable | Used by | Notes |
|---|---|---|
| OLTP_DSN | bond pages, marketer and cause names | app_rw; LABELS_DSN still accepted as a fallback |
| CH_ADDR, CH_USER, CH_PASSWORD, CH_DATABASE | dashboards, goisan | dashboards are not mounted without CH_ADDR |
| REDIS_ADDR, REDIS_PASSWORD | dashboard cache | optional; dashboards work without it |
| MIGRATE_DSN | goisan migrate* | migrator role; DATABASE_URL is deliberately ignored |

### goisan

Commands: migrate, migrate:status, migrate:rollback, make:migration, db:check.

- Postgres runs before ClickHouse (ordering rule). Postgres rollback is by batch;
  ClickHouse rollback is by step and needs an explicit --store.
- Hosts ending in supabase.co or supabase.com are always refused, for status too.
- APP_ENV=production requires --force for any write.
- make:migration numbers after the frozen sets (Postgres 0017+, ClickHouse 0010+)
  and writes an ADR reminder into both files.
- route:list and the queue/scheduler commands are deferred until routes move
  out of cmd/server into a package goisan can import.

### Embedded migrations

database.FS now embeds the frozen sets (migrations/postgres, migrations/clickhouse).
The drafts stay on disk, unembedded, until the owner approves removing them.
Verified on a scratch database and a throwaway ClickHouse 24.8 container:
16 + 9 applied, status, rollback, re-apply all pass.

### Image and CI

- Dockerfile: static binaries (CGO off, trimpath, -s -w) on
  distroless/static nonroot; target size under 30 MB. APP_ENV defaults to
  production in the image, so preview routes are off unless overridden.
- CI (GitHub Actions): lint (templ drift, gofmt, vet, golangci-lint), unit and
  boundary tests with -race (cgo is available on the runner, unlike the local
  Windows setup), integration (Postgres 16 + pg_partman, 00_roles.sql,
  goisan migrate on both stores, a 20k-bond deterministic seed, repository
  integration tests), and an image build with a size check. Nothing is pushed.

## Consequences

- Before go-live: authentication and tenant resolution from the session must
  replace the URL association id, then the production gate can be lifted route
  by route.
- The ADR-0001 staging benchmark still gates go-live.
- CI has not run yet: there is no remote push in this phase. The first push will
  validate the workflow.

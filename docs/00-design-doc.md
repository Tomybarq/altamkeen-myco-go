# MyCo — Design Document & Concept Map

> **Project:** MyCo — a multi-tenant commerce ledger with built-in analytics.
> **Stack:** Go 1.26 (Go 1.22+ language features) · PostgreSQL 16 (OLTP) · ClickHouse 24 (OLAP) · Redis 7 (cache/session/queue) · Debezium + Kafka (CDC) · `templ` (views).
> **Status:** Database-first. Sections 1–4 are the contract; Sections 5–7 are the implementation that conforms to it.

---

## 1. What we are building

MyCo is a Laravel-inspired Go web application (monolith-first, API-ready) with a **hard dual-store split**:

- **Postgres 16 (OLTP):** transactional writes for tenants (`organizations`), `users`, `customers`, `products`, `orders`, `order_items`, `transactions` (payments ledger), `order_events`, `audit_logs`. ACID, foreign keys, row-level integrity.
- **ClickHouse 24 (OLAP):** every aggregation over millions of rows — dashboards, revenue rollups, top products, funnel/status breakdowns, cohort/LTV, payment health. Columnar compression + sort-key pruning + incremental materialized views.
- **Redis 7:** sessions, cache, queue backend, token-bucket rate limiter.
- **Ingest:** Debezium CDC (Postgres logical replication → Kafka → ClickHouse `Kafka` engine + materialized views) for facts that need ≤ 5s freshness, plus a Go **batch ETL** worker (watermarked, idempotent) for dimensions and reconciliation.

```
                         ┌───────────────────────────────────────────────┐
   Browser / API client  │  Go monolith (chi + templ + Illuminate pkgs)   │
            │            │  routes → middleware → controllers → services │
            ▼            │        │                       │              │
      ┌──────────┐       │        ▼                       ▼              │
      │  :8080   │◄──────┤  OLTP Repository        AnalyticsRepository  │
      └──────────┘       │  (internal/orm)         (internal/analytics) │
                         │        │                       │              │
                         └────────┼───────────────────────┼──────────────┘
                                  ▼                       ▼
                         ┌────────────────┐      ┌──────────────────┐
                         │ PostgreSQL 16  │      │  ClickHouse 24   │
                         │  OLTP writes   │      │  OLAP reads      │
                         └───────┬────────┘      └────────▲─────────┘
                                 │ WAL (pgoutput)           │ Kafka engine + MVs
                                 ▼                          │
                    ┌─────────────────────────┐            │
                    │ Debezium → Kafka topics │────────────┘
                    │ cdc.public.<table>      │   + Batch ETL worker (dims, reconcile,
                    └─────────────────────────┘     backfill) via goisan ingest:run
```

---

## 2. Architecture decisions (ADRs)

### ADR-01 — HTTP router: **`chi` v5** (over Fiber, over raw stdlib)

| Option | For | Against | Verdict |
|---|---|---|---|
| `net/http` stdlib (1.22 patterns) | Zero deps, `httptest` trivial | No groups/named routes per-router, manual middleware chaining, weaker `route:list` | Viable base, not ergonomic enough for a framework |
| **chi v5** | 100% `http.Handler`/`http.HandlerFunc` compatible, stdlib contexts, `middleware.*`, `Route`/`Group`/`With`, zero allocations on hot path, works with `httptest`, `otelhttp`, `promhttp` | One small dependency | **CHOSEN** |
| Fiber v2/v3 | Fast on `fasthttp`, Laravel-ish API | Incompatible with `net/http` handlers (`http.Handler` ecosystem: promhttp, otelhttp, httptest, `http.FileServer`); own `ctx` type breaks `context.Context` discipline; custom middleware wrappers everywhere | Rejected |

**Decision:** `chi` v5. It preserves full stdlib compatibility (critical for OpenTelemetry, Prometheus and `httptest` feature tests) while giving us Laravel-style route groups and named routes. Fiber's performance edge is irrelevant next to Postgres/ClickHouse I/O.

### ADR-02 — Data access: **hand-rolled Eloquent-like ORM over `database/sql` + `pgx/v5/stdlib`** (over GORM, over sqlc)

| Option | For | Against | Verdict |
|---|---|---|---|
| GORM | Batteries included, hooks, soft delete | Reflection-heavy, implicit queries, easy to accidentally run analytical scans, hard to reason about SQL, leaky API | Rejected |
| sqlc | Compile-time SQL, zero reflection | Code-gen step per query; no "Eloquent ergonomics" (relationships, scopes, hooks) requested by the brief; awkward for generic repositories | Rejected for the core; SQL for analytics is hand-written anyway |
| **Thin ORM (`internal/orm`)** | Generic typed queries, explicit SQL generation (testable without a DB), soft deletes, hooks, relationships, `$n` placeholders, zero magic beyond struct-tag scanning | More code to maintain (~1k LoC) | **CHOSEN** |

`pgx` v5 stdlib driver is used under `database/sql` (portable `Queryer`/`Execer` interfaces, `CopyFrom` for the bulk seeder through native pgx).

### ADR-03 — Analytics store: **ClickHouse 24** (over Snowflake)

| Criterion | ClickHouse 24 | Snowflake |
|---|---|---|
| Cost model | Self-hosted OSS, fixed infra | Per-second credits + storage; cost guardrails needed |
| Latency on 10⁷–10⁸ rows | Sub-second with `MergeTree` + `AggregatingMergeTree` MVs | 1–5s, warehouse warm-up cost |
| Local/dev parity | Same binary in docker-compose | Cloud account required |
| Compression | Per-column codecs (`Delta`, `DoubleDelta`, `Gorilla`, `ZSTD`) | Micro-partition auto |
| Exactly-once-ish dedup | `ReplacingMergeTree(version, is_deleted)` + query-time `FINAL`/`argMax` | `MERGE` |

**Decision:** ClickHouse. It is the primary store. `app/contracts.AnalyticsRepository` is the port; a Snowflake adapter can be dropped in without touching controllers (Section 2.8 specifies the Snowflake mapping: XS/S warehouses, clustering keys, micro-partition pruning, credit guardrails).

### ADR-04 — Ingest: **Debezium CDC for facts, batch ETL for dims/reconcile** (hybrid, per-table)

| Table | Volume | Freshness need | Path |
|---|---|---|---|
| `orders`, `order_items`, `transactions` | very high | ≤ 5s | CDC (logical replication → Kafka → ClickHouse Kafka engine → `ReplacingMergeTree`) |
| `order_events` | very high | ≤ 10s | CDC (append-only, `MergeTree`) |
| `customers`, `products`, `organizations` | low/medium | ≤ 5 min | Batch ETL incremental on `updated_at` watermark **and** CDC for deletes? → batch with soft-delete flag propagation (single writer avoids conflicts) |
| Backfill / repair | — | n/a | Batch ETL full load from Postgres snapshot by `id` keyset |
| `audit_logs`, `personal_access_tokens`, sessions, `failed_jobs`, `etl_watermarks` | — | — | **Never replicated** (PII/security/operational) |

Rationale: Debezium captures `INSERT/UPDATE/DELETE` with LSN ordering and low latency for the high-volume fact tables without polling. Dimensions change slowly; a 5-minute watermarked batch job is simpler, avoids dual-writer conflicts on `ReplacingMergeTree`, and self-heals drift. Details in `docs/03-ingest-pipeline.md`.

### ADR-05 — Templating: **`templ`** (Blade equivalent)

Type-safe, compiled to Go, components are functions (`templ.Component`), layouts take a `body templ.Component` parameter, CSRF is a helper component. `html/template` lacks components/composition and defers errors to runtime.

### ADR-06 — Conventions

- **IDs:** `BIGINT GENERATED ALWAYS AS IDENTITY` internally (compact, monotonic, good for ClickHouse `UInt64` and Kafka ordering); `UUID` `public_id` exposed in URLs/APIs (non-enumerable). `gen_random_uuid()` (pgcrypto built-in since PG13).
- **Money:** `BIGINT` minor units (cents) + `CHAR(3)` ISO-4217. Never floats. Checks enforce `total = subtotal - discount + tax`.
- **Time:** `TIMESTAMPTZ` in Postgres, `DateTime64(3, 'UTC')` in ClickHouse. Day buckets use UTC (`toStartOfDay`), org-local reporting is a future dimension.
- **Soft deletes:** `deleted_at TIMESTAMPTZ NULL` on tenant-owned mutable rows; all ORM queries add `deleted_at IS NULL` unless `WithTrashed()`.
- **Tenancy:** every business row carries `organization_id`; repositories take a `TenantID` from the authenticated user's session/token (never from the request body).
- **Errors:** typed sentinel errors (`apperr`) → HTTP status mapping in one place; validation → `422 {errors: {field: [..]}}`.

### ADR-07 — Redis usage & rate limiting

Sessions (hashed session id → user id, TTL 2h sliding), cache, queue lists + delayed ZSET, and a **token bucket** rate limiter implemented as an atomic Lua script (`HMGET`/`HSET`/`PEXPIRE`) keyed by `rl:{route}:{ip}`. Fail-open if Redis is unavailable (logged, metric `myco_ratelimit_redis_errors_total`).

---

## 3. Laravel → Go mapping

| Laravel | MyCo (Go) |
|---|---|
| `artisan` | `cmd/goisan` (`internal/framework/console`) |
| Service container / facades | `internal/framework/container` (typed `Bind`/`Singleton`/`Make`) |
| `routes/web.php`, `routes/api.php` | `routes/web.go`, `routes/api.go`, `routes/console.go` |
| Route groups / named routes | `internal/framework/router` (chi wrapper, `Name`, `URL`) |
| Middleware | `internal/framework/middleware` (stdlib `func(http.Handler) http.Handler`) |
| FormRequest validation (`required|email|max:255`) | `internal/framework/validator` (rule strings, `en`/`ar` messages) |
| Eloquent models, scopes, hooks, soft deletes | `internal/orm` (`orm.Store[T]`, `Model` interfaces, `SoftDeletes`) |
| Eloquent relationships | `orm.BelongsTo[T]`, `orm.HasMany[T]`, `orm.ManyToMany[T]` |
| Blade layouts / components | `resources/views` (`templ`, layout takes `body templ.Component`) |
| `@csrf` | `views.CSRFField(token)`, `middleware.CSRF` |
| Migrations (`up`/`down`, batches) | `database/migrations/*.up.sql|*.down.sql` + `internal/framework/migrator` (batch table `schema_migrations`) |
| Seeders & factories | `database/seeders`, `database/factories` + `goisan db:seed` / `seed:big` |
| Queues + `failed_jobs` | `internal/framework/queue` (Redis list + delayed ZSET, retries/backoff, `failed_jobs` table) |
| Scheduler (`schedule:run`) | `internal/framework/scheduler` (`goisan schedule:work`) |
| Sanctum tokens | `personal_access_tokens` (SHA-256 hash stored) + `middleware.AuthToken` |
| Sessions | Redis-backed cookie sessions + `middleware.Session` |
| `app/Http/Controllers`, `Requests`, `Resources` | `app/http/controllers`, `app/http/requests`, `app/http/resources` |
| `app/Services`, `app/Repositories` | `app/services`, `app/repositories` (OLTP) |
| API Resource envelope | `internal/framework/httpx`: `{data, meta, errors}` |
| `Log` / `slog` | `log/slog` JSON handler with request_id |
| Telescope / metrics | OpenTelemetry traces + Prometheus `/metrics` |
| `.env` | `.env` parsed by `internal/framework/config` |

---

## 4. OLTP ⇄ OLAP boundary contract (normative)

**R1 — Write path.** All `INSERT/UPDATE/DELETE` go through `internal/orm` → Postgres. `internal/analytics` has no write methods exposed to HTTP handlers.

**R2 — Analytical read path.** Any query that (a) aggregates (`SUM/COUNT/AVG/GROUP BY`) over a table expected to exceed ~100k rows, (b) scans an unbounded date range, or (c) drives a dashboard/chart/export **MUST** call `app/contracts.AnalyticsRepository`. Postgres is never used for these.

**R3 — Permitted Postgres aggregates.** Only bounded, index-backed lookups: `COUNT(*)` on a single order's items, `SELECT ... WHERE id = $1`, `EXISTS` checks, keyset pagination over an index. No `GROUP BY` over `orders`, `order_items`, `transactions`, `order_events`.

**R4 — No cross-store JOIN at request time.** ClickHouse tables are denormalized (`analytics.order_items` carries `country`, `category`, `status`) or joined to small replicated dimensions (`analytics.dim_products`) inside ClickHouse.

**R5 — Freshness.** Dashboards read eventually-consistent ClickHouse data (SLO: facts ≤ 5s p95, dims ≤ 5 min). They never fall back to Postgres.

**R6 — Store isolation is structural.** `internal/analytics/...` must not import `database/sql` with a Postgres driver, `pgx`, or `internal/orm`. `app/repositories` (OLTP) must not import `internal/analytics`. Enforced by `tests/architecture_test.go` (import-graph test) and code review.

**R7 — Composition at the edge.** A page may show transactional detail (Postgres) and analytics widgets (ClickHouse); composition happens in the controller/handler, never in SQL.

**R8 — Migrations are ordered.** Postgres DDL → ClickHouse DDL → pipeline DDL/config → seeders. Breaking column changes are additive-first (expand → migrate → contract).

### Analytical queries forbidden on Postgres (the boundary, enumerated)

| ID | Query | Served by |
|---|---|---|
| Q1 | Daily revenue trend (30/90/365d) | `analytics.mv_daily_revenue` |
| Q2 | Top products by revenue (30d) | `analytics.mv_product_sales_daily` + `dim_products` |
| Q3 | Order status breakdown / conversion funnel | `analytics.mv_daily_revenue` (by status) |
| Q4 | AOV + order-count trend | `analytics.mv_daily_revenue` |
| Q5 | Revenue by country | `analytics.order_items` |
| Q6 | Payment/refund health by provider | `analytics.mv_tx_daily` |
| Q7 | Customer LTV leaderboard | `analytics.mv_customer_lifetime` + `dim_customers` |
| Q8 | Hourly order volume heatmap (7d) | `analytics.orders` |
| Q9 | 12-month revenue rollup | `analytics.mv_daily_revenue` |
| Q10 | Repeat-purchase rate | `analytics.order_items` / `mv_customer_lifetime` |

Any of these appearing in a Postgres migration, repository, or raw query is a defect.

---

## 5. Request lifecycle

```
HTTP → RequestID → RealIP → Recover → Logger → Metrics → (web: Session → CSRF | api: AuthToken)
     → RateLimit(Redis token bucket) → Router → Controller
     → FormRequest.Validate (validator, 422 bag)
     → Service (OLTP tx via orm.Store)  and/or  AnalyticsRepository (ClickHouse)
     → httpx.JSON / templ View → Response (X-Request-ID, X-Trace-ID)
```

## 6. Non-functional targets

| Concern | Target |
|---|---|
| OLTP p95 (single order read) | < 15 ms |
| OLAP p95 (dashboard, 10⁷ rows seeded) | < 400 ms |
| CDC freshness p95 | ≤ 5 s |
| ClickHouse compression | ≥ 6× logical→disk on fact tables (see Section 2.6) |
| Graceful shutdown | drain ≤ 15 s (`SIGTERM` → stop accept → wait in-flight → close pools) |
| Image size | distroless, < 30 MB |
| Test suite | race-clean, unit tests DB-free, integration tests gated by env |

# Goisan: Laravel ergonomics, Go runtime
## Delivery plan + Deliverable 1 (Design Doc) + Deliverable 2 (Section 1, OLTP schema)

Status: **DRAFT for review, Gate A.** Per the hard constraint, no Go code, models, controllers or views exist yet. Nothing below Section 1 gets built until this is approved.

Working domain assumption (needed to make the schema concrete): a **multi-tenant commerce / donations platform** (tenants, staff users, customers, products, orders, order items, payments, refunds, audit trail). This fits the transactional + analytical split the brief asks for. Swap the domain at Gate A if you have a different one in mind; the architecture doesn't change, only the entity tables.

---

## 0. Step-by-step delivery plan (with approval gates)

| Phase | Deliverable | Output | Gate |
|---|---|---|---|
| 0 | D1 Design doc + concept map; D2 Section 1 OLTP schema | This document | **Gate A**: approve domain, ERD, DDL, partitioning, retention, boundary |
| 1 | Section 2 Columnar schema (ClickHouse 24) | Table DDL, ORDER BY / PARTITION BY / TTL, codec table, MVs, query catalog with scan volume + p95 targets | **Gate B** |
| 2 | Section 3 Ingest pipeline | Debezium/Kafka/sink configs, topic + schema-evolution policy, freshness SLAs, DLQ/replay runbook, lag metrics | **Gate C** = DB design freeze v1 |
| 3 | Section 4 Migrations, seeders, synthetic generator | Versioned PG + CH migrations, factories, `seed:big` (10M orders / 30M items / 12M payments), raw-SQL benchmark baseline | **Gate D**: query catalog meets p95 targets on raw SQL before any app code |
| 4 | Section 5 Data access layer | ORM (Postgres only), `AnalyticsRepository` (ClickHouse + Snowflake stub), container bindings, `olapguard` linter | review |
| 5 | Section 6 Application layer | Framework core + vertical slice: Orders (list/detail on PG, dashboard on CH) | review |
| 6 | Section 7 CLI, tests, benchmarks, CI, Docker | `goisan`, Makefile, distroless image < 30 MB, compose, GitHub Actions | review |
| 7 | Runnable scaffold | `go.mod`, entrypoints, `.env.example`, all files; passes `go test ./... -race`, `go vet`, `golangci-lint` | release |

Ordering rule enforced in every phase: **OLTP schema → columnar schema → pipeline → seeders → data access → application.**

---

## 1. Deliverable 1: Design doc & concept map

### 1.1 Architecture decisions

**Router: `chi` v5 (over Fiber and bare stdlib)**
- Fiber sits on fasthttp: not `net/http` compatible, so `otelhttp`, `httptest`, `http.Handler` middleware and most of the ecosystem need adapters. fasthttp also reuses request contexts, which makes passing `*fiber.Ctx` into goroutines a real bug source. Its raw-throughput edge doesn't matter when the bottleneck is Postgres/ClickHouse I/O.
- Go 1.22 `ServeMux` now has method + wildcard patterns, but no route groups, per-group middleware, mounting or route listing (`route:list`).
- chi is pure `net/http`, zero external deps, gives groups, `Mount`, `chi.Walk` (powers `goisan route:list`), and keeps `context.Context` native. Named routes and route-model binding are a thin layer we add on top.

**OLTP access: hybrid, codegen-backed ORM on `pgx` v5 (not GORM, not pure sqlc)**
- GORM: heavy runtime reflection, implicit queries, weak `context` discipline, hard to statically prove "no aggregates on OLTP".
- Pure sqlc: excellent type safety but no Eloquent ergonomics (relations, scopes, hooks, soft deletes).
- Choice: `goisan make:model` **generates** per-model column constants, scan/insert funcs and relation helpers; a small generic `orm.Query[T]` builder composes them. Reflection is used only inside the generator, never at request time. Complex hot-path queries can still be sqlc-generated into the same repositories.

**Analytics store: ClickHouse 24 (Snowflake as an adapter)**
- ClickHouse: self-hosted in compose for local dev and CI benchmarks, sub-second aggregations over 100M+ rows, per-column codecs, `TTL`, incremental materialized views (`AggregatingMergeTree`), native Kafka ingestion, no per-query cost.
- Snowflake: seconds-level latency on cold warehouses, credit cost per dashboard refresh, no local emulator for CI. Kept behind the same `AnalyticsRepository` interface for customers who require it (sizing and credit guardrails specified in Section 2).
- ClickHouse driver: `clickhouse-go` v2 native protocol (columnar batch inserts, LZ4 on the wire). sqlc has no supported ClickHouse engine, so typed query functions are hand-written and covered by fixture tests.

**Ingest: Debezium CDC for high-volume/fresh tables, batch ETL for slow-changing dimensions**
| Table class | Volume / freshness | Path | Why |
|---|---|---|---|
| orders, order_items, payments | 10^5 to 10^6 writes/day, dashboards need ≤ 5 to 30 s | Debezium (pgoutput) → Kafka → ClickHouse | Low latency, captures updates (status transitions), no polling load on PG |
| outbox_events (business events) | high, append-only | Debezium Outbox Event Router → Kafka | Events written in the same tx as the state change; exactly the facts the funnel needs |
| audit_logs | high, append-only | Debezium | Long retention in CH (5 yrs), short in PG (12 months) |
| tenants, users, customers, products | low churn, ≤ 15 min OK | CDC as well (cheap) **plus** nightly batch snapshot for reconciliation and backfill | CDC keeps dims fresh; batch snapshot repairs drift and powers backfills |
| raw clickstream / telemetry | very high, not transactional | App → Kafka directly, **never Postgres** | Not a transactional write; keeps OLTP WAL small |

Semantics: **at-least-once** end to end, made effectively-once in ClickHouse by `ReplacingMergeTree(version)` where `version` = source LSN, plus `event_id` dedup for events. Details in Section 3.

**Queue: Redis Streams with consumer groups (thin in-house) over asynq**
- Laravel parity needs `failed_jobs` in the database, `queue:work`, `queue:retry`, per-job backoff. Streams give at-least-once with `XREADGROUP` + `XAUTOCLAIM` for stuck jobs in about 400 lines we fully control; failures land in Postgres `failed_jobs`.

**Other picks**: sessions `scs` + Redis store; config via typed structs + `caarlos0/env`; scheduler `robfig/cron` v3 with a Redis lock (`onOneServer`); passwords argon2id; IDs = internal `bigint` identity + public **UUIDv7** generated in the app (time-ordered: good B-tree locality, and lets us derive the partition range from a payment's public id).

### 1.2 Laravel → Go concept map

| Laravel | Goisan (Go) | Notes |
|---|---|---|
| `artisan` | `goisan` (cobra) | serve, migrate, make:*, db:seed, queue:work, route:list, tinker |
| Service Container | `framework/container`: `Bind[T]`, `Singleton[T]`, `Make[T](ctx)` | Generics, explicit factories, no reflection autowiring |
| Service Providers | `bootstrap/providers.go` with `Register()` / `Boot(ctx)` | Deterministic boot order |
| Facades | none, explicit DI | Hidden globals break testability and the store boundary |
| `routes/web.php`, `api.php` | `routes/web.go`, `routes/api.go` on chi | Named routes, groups, `/api/v1` |
| Route model binding | `router.Bind("order", resolver)` middleware | Resolved model in `context` |
| Middleware | `func(http.Handler) http.Handler` | Global + group stacks |
| Eloquent | `framework/orm` (`Model`, `HasMany`, `BelongsTo`, `BelongsToMany`, scopes, hooks, soft deletes) | **Postgres only** |
| Query Builder | `orm.Query[T]` | Typed columns from codegen |
| Migrations | `database/migrations/postgres/*.sql`, `database/migrations/clickhouse/*.sql` | Versioned up/down, batches |
| Seeders / Factories | `database/seeders`, `database/factories` (deterministic seed) | Same IDs feed both stores |
| Blade | `templ` | Layouts via component composition, CSRF helper |
| Form Requests | struct with `Rules() map[string]string`, `Authorize(ctx)` | 422 field bag |
| Validation rule strings | `framework/validation`: `"required|email|max:255"` | `lang/ar`, `lang/en` |
| API Resources | `app/Http/Resources` | Envelope `{data, meta, errors}` |
| Queues / Jobs / Horizon | Redis Streams worker + Prometheus queue metrics | `failed_jobs` in PG |
| Scheduler | `routes/console.go` + cron + Redis lock | |
| Sanctum | `personal_access_tokens` + session cookies | Abilities per token |
| Events / Listeners | in-process bus + transactional outbox | Outbox feeds analytics |
| Tinker | `goisan tinker` (yaegi interpreter with container preloaded) | Limited vs PHP; SQL console fallback |
| Logging | `log/slog` JSON, request ID in every record | |
| Telescope-ish | OpenTelemetry traces + `/metrics` | |

### 1.3 The OLTP / OLAP boundary contract

**Rule:** Postgres serves transactional writes and bounded reads only. Any aggregation over an unbounded or large set (`GROUP BY`, `SUM`, `AVG`, `COUNT(*)` over ranges, percentiles, distinct counts, time bucketing) is served by ClickHouse.

Allowed on Postgres:
1. Point lookups by PK / unique key.
2. Keyset-paginated lists with `LIMIT ≤ 100` on an index-backed order (no `OFFSET`, no total counts).
3. Aggregates bounded by a single parent inside a write transaction (e.g. summing the lines of **one** order while placing it), annotated `//olapguard:allow bounded`.

Enforced in five layers:
1. **Packages:** `internal/store/oltp` (pgx) and `internal/store/olap` (clickhouse-go) are separate; OLTP repository interfaces expose no method that returns a metric.
2. **Types:** dashboard/report controllers receive only `AnalyticsRepository` interfaces from the container; they can't obtain a `*pgxpool.Pool`.
3. **Static analysis:** `depguard` forbids `app/Http/Controllers/Dashboard/**` and `app/Reports/**` from importing `internal/store/oltp`; custom `go/analysis` linter **`olapguard`** fails the build when a SQL literal in `internal/store/oltp` contains `GROUP BY`, `SUM(`, `AVG(`, `COUNT(`, `percentile` or `date_trunc` without the bounded annotation.
4. **Database:** app role `app_rw` has `statement_timeout = 2s`, DML only; no analytics role exists on Postgres at all.
5. **Tests:** dashboard feature tests attach a pgx query tracer and assert **zero** Postgres queries and ≥ 1 ClickHouse query; CI runs the feature suite with `pg_stat_statements` and fails on any captured aggregate statement.

### 1.4 Targets and volume assumptions (sizing basis)

| Entity | Rows / year | Notes |
|---|---|---|
| tenants | 1,000 | |
| customers | 5M | |
| products | 200k | |
| orders | 50M | |
| order_items | 150M | ~3 lines/order |
| payments | 60M | incl. retries & refunds |
| outbox_events | 200M | 7-day PG retention |
| audit_logs | 100M | 12-month PG retention |

Latency targets: OLTP API p95 < 50 ms; dashboard queries on MVs p95 < 50 ms; ad-hoc catalog queries over 100M+ raw rows p95 < 500 ms; CDC lag p95 < 5 s.

---

## 2. Deliverable 2: Section 1, OLTP data model (PostgreSQL 16)

### 2.1 ERD

```mermaid
erDiagram
  TENANTS ||--o{ USERS : "employs"
  TENANTS ||--o{ CUSTOMERS : "serves"
  TENANTS ||--o{ PRODUCTS : "sells"
  TENANTS ||--o{ ORDERS : "owns"
  TENANTS ||--o{ IDEMPOTENCY_KEYS : "scopes"
  CUSTOMERS ||--o{ ORDERS : "places"
  ORDERS ||--|{ ORDER_ITEMS : "contains (1..n)"
  PRODUCTS ||--o{ ORDER_ITEMS : "sold as"
  ORDERS ||--o{ PAYMENTS : "settled by"
  PAYMENTS |o--o{ PAYMENTS : "refunded by (optional parent)"
  USERS ||--o{ PERSONAL_ACCESS_TOKENS : "owns"
  USERS |o--o{ AUDIT_LOGS : "performs (nullable actor)"
  TENANTS ||--o{ OUTBOX_EVENTS : "emits"
```

Cardinality and optionality:
- tenant 1 to many users / customers / products / orders (mandatory tenant on every row).
- customer 1 to 0..n orders; order to exactly 1 customer.
- order 1 to 1..n order_items (≥ 1 enforced by service in the placing tx).
- order 1 to 0..n payments; refund payment to 0..1 parent charge.
- audit_log actor is nullable (system/job actions).

### 2.2 Conventions

- PK: `id bigint GENERATED ALWAYS AS IDENTITY`. Public identifier: `public_id uuid` **UUIDv7, generated by the app** (no DB default, so nothing silently falls back to random v4).
- Money: `bigint` minor units + `char(3)` ISO currency. Never `numeric` floats in hot paths.
- Enumerations: `text` + `CHECK` (not PG `ENUM`): adding a value is a cheap constraint swap, and maps 1:1 to ClickHouse `LowCardinality(String)` / `Enum8`.
- Timestamps: `timestamptz`, `created_at` and `updated_at` `NOT NULL DEFAULT now()`, `updated_at` maintained by trigger.
- Soft deletes (`deleted_at`) on **master data only**: tenants, users, customers, products. Financial and log tables are immutable or state-machine driven: never soft-deleted. Every unique constraint on a soft-deletable table is a **partial** unique index `WHERE deleted_at IS NULL`.
- Tenant safety: parents carry `UNIQUE (tenant_id, id)`; children reference `(tenant_id, parent_id)`, so a cross-tenant reference is impossible at the DB level.
- Optimistic locking: `version integer` on rows edited concurrently (products, orders).
- Roles: `app_migrator` (DDL), `app_rw` (DML, `statement_timeout=2s`, `idle_in_transaction_session_timeout=10s`), `debezium_repl` (REPLICATION + SELECT on published tables).

### 2.3 DDL

```sql
-- 0001_extensions_and_helpers.up.sql
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE SCHEMA IF NOT EXISTS partman;
CREATE EXTENSION IF NOT EXISTS pg_partman SCHEMA partman;

CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END $$;

-- Framework bookkeeping (goisan migrate)
CREATE TABLE goisan_migrations (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  version     bigint      NOT NULL UNIQUE,
  name        text        NOT NULL,
  batch       integer     NOT NULL CHECK (batch > 0),
  applied_at  timestamptz NOT NULL DEFAULT now()
);
```

```sql
-- 0002_tenants.up.sql
CREATE TABLE tenants (
  id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id         uuid        NOT NULL UNIQUE,
  slug              citext      NOT NULL,
  name              text        NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  default_currency  char(3)     NOT NULL DEFAULT 'SAR' CHECK (default_currency ~ '^[A-Z]{3}$'),
  locale            text        NOT NULL DEFAULT 'ar'  CHECK (locale IN ('ar','en')),
  timezone          text        NOT NULL DEFAULT 'Asia/Riyadh',
  status            text        NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended')),
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  deleted_at        timestamptz
);
CREATE UNIQUE INDEX tenants_slug_uq ON tenants (slug) WHERE deleted_at IS NULL;
CREATE TRIGGER tenants_updated_at BEFORE UPDATE ON tenants
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

```sql
-- 0003_users_and_tokens.up.sql
CREATE TABLE users (
  id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id          uuid        NOT NULL UNIQUE,
  tenant_id          bigint      NOT NULL REFERENCES tenants(id) ON DELETE RESTRICT,
  email              citext      NOT NULL,
  name               text        NOT NULL,
  password_hash      text        NOT NULL,              -- argon2id encoded
  role               text        NOT NULL DEFAULT 'staff'
                       CHECK (role IN ('owner','admin','staff','viewer')),
  locale             text        NOT NULL DEFAULT 'ar' CHECK (locale IN ('ar','en')),
  email_verified_at  timestamptz,
  last_login_at      timestamptz,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  deleted_at         timestamptz,
  CONSTRAINT users_tenant_id_uq UNIQUE (tenant_id, id)
);
CREATE UNIQUE INDEX users_tenant_email_uq ON users (tenant_id, email) WHERE deleted_at IS NULL;
CREATE TRIGGER users_updated_at BEFORE UPDATE ON users
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE personal_access_tokens (
  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  user_id       bigint      NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name          text        NOT NULL,
  token_hash    bytea       NOT NULL UNIQUE CHECK (length(token_hash) = 32), -- sha256
  abilities     text[]      NOT NULL DEFAULT '{*}',
  last_used_at  timestamptz,
  expires_at    timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pat_user_idx ON personal_access_tokens (user_id);
CREATE INDEX pat_expiry_idx ON personal_access_tokens (expires_at) WHERE expires_at IS NOT NULL;
CREATE TRIGGER pat_updated_at BEFORE UPDATE ON personal_access_tokens
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

```sql
-- 0004_customers.up.sql
CREATE TABLE customers (
  id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id            uuid        NOT NULL UNIQUE,
  tenant_id            bigint      NOT NULL REFERENCES tenants(id) ON DELETE RESTRICT,
  full_name            text        NOT NULL,
  email                citext,
  phone                text CHECK (phone ~ '^\+[1-9][0-9]{6,14}$'),   -- E.164
  country              char(2) CHECK (country ~ '^[A-Z]{2}$'),
  city                 text,
  acquisition_channel  text        NOT NULL DEFAULT 'direct',
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  deleted_at           timestamptz,
  CONSTRAINT customers_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT customers_contact_ck CHECK (email IS NOT NULL OR phone IS NOT NULL)
);
CREATE UNIQUE INDEX customers_tenant_email_uq ON customers (tenant_id, email)
  WHERE deleted_at IS NULL AND email IS NOT NULL;
CREATE UNIQUE INDEX customers_tenant_phone_uq ON customers (tenant_id, phone)
  WHERE deleted_at IS NULL AND phone IS NOT NULL;
CREATE INDEX customers_tenant_list_idx ON customers (tenant_id, created_at DESC, id DESC)
  WHERE deleted_at IS NULL;
CREATE INDEX customers_name_trgm_idx ON customers USING gin (full_name gin_trgm_ops)
  WHERE deleted_at IS NULL;
CREATE TRIGGER customers_updated_at BEFORE UPDATE ON customers
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

```sql
-- 0005_products.up.sql
CREATE TABLE products (
  id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id    uuid        NOT NULL UNIQUE,
  tenant_id    bigint      NOT NULL REFERENCES tenants(id) ON DELETE RESTRICT,
  sku          text        NOT NULL,
  name_ar      text,
  name_en      text,
  category     text        NOT NULL,
  price_minor  bigint      NOT NULL CHECK (price_minor >= 0),
  currency     char(3)     NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  stock_qty    integer     NOT NULL DEFAULT 0 CHECK (stock_qty >= 0),
  is_active    boolean     NOT NULL DEFAULT true,
  version      integer     NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now(),
  deleted_at   timestamptz,
  CONSTRAINT products_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT products_name_ck CHECK (name_ar IS NOT NULL OR name_en IS NOT NULL)
);
CREATE UNIQUE INDEX products_tenant_sku_uq ON products (tenant_id, sku) WHERE deleted_at IS NULL;
CREATE INDEX products_catalog_idx ON products (tenant_id, category, id)
  INCLUDE (name_ar, name_en, price_minor, currency)
  WHERE deleted_at IS NULL AND is_active;
CREATE TRIGGER products_updated_at BEFORE UPDATE ON products
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

```sql
-- 0006_orders.up.sql
CREATE TABLE orders (
  id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id       uuid        NOT NULL UNIQUE,
  tenant_id       bigint      NOT NULL REFERENCES tenants(id) ON DELETE RESTRICT,
  customer_id     bigint      NOT NULL,
  number          text        NOT NULL,                       -- ORD-2026-000123
  status          text        NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending','paid','fulfilled','cancelled',
                                      'refunded','partially_refunded')),
  channel         text        NOT NULL DEFAULT 'web'
                    CHECK (channel IN ('web','api','pos','mobile')),
  currency        char(3)     NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  subtotal_minor  bigint      NOT NULL CHECK (subtotal_minor >= 0),
  discount_minor  bigint      NOT NULL DEFAULT 0 CHECK (discount_minor >= 0),
  tax_minor       bigint      NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
  total_minor     bigint      NOT NULL,
  placed_at       timestamptz NOT NULL DEFAULT now(),
  paid_at         timestamptz,
  cancelled_at    timestamptz,
  version         integer     NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT orders_tenant_id_uq     UNIQUE (tenant_id, id),
  CONSTRAINT orders_tenant_number_uq UNIQUE (tenant_id, number),
  CONSTRAINT orders_customer_fk FOREIGN KEY (tenant_id, customer_id)
    REFERENCES customers (tenant_id, id) ON DELETE RESTRICT,
  CONSTRAINT orders_total_ck CHECK (total_minor = subtotal_minor - discount_minor + tax_minor
                                    AND total_minor >= 0),
  CONSTRAINT orders_paid_ck      CHECK (status NOT IN ('paid','fulfilled') OR paid_at IS NOT NULL),
  CONSTRAINT orders_cancelled_ck CHECK (status <> 'cancelled' OR cancelled_at IS NOT NULL)
);
CREATE INDEX orders_tenant_list_idx     ON orders (tenant_id, placed_at DESC, id DESC);
CREATE INDEX orders_tenant_customer_idx ON orders (tenant_id, customer_id, placed_at DESC);
CREATE INDEX orders_pending_sweep_idx   ON orders (placed_at) WHERE status = 'pending';
CREATE TRIGGER orders_updated_at BEFORE UPDATE ON orders
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE order_items (
  id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  tenant_id         bigint      NOT NULL,
  order_id          bigint      NOT NULL,
  product_id        bigint      NOT NULL,
  line_no           smallint    NOT NULL CHECK (line_no > 0),
  sku               text        NOT NULL,          -- snapshot at purchase
  product_name      text        NOT NULL,          -- snapshot at purchase
  quantity          integer     NOT NULL CHECK (quantity > 0),
  unit_price_minor  bigint      NOT NULL CHECK (unit_price_minor >= 0),
  discount_minor    bigint      NOT NULL DEFAULT 0 CHECK (discount_minor >= 0),
  line_total_minor  bigint      NOT NULL,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT order_items_line_uq UNIQUE (tenant_id, order_id, line_no),
  CONSTRAINT order_items_order_fk FOREIGN KEY (tenant_id, order_id)
    REFERENCES orders (tenant_id, id) ON DELETE CASCADE,
  CONSTRAINT order_items_product_fk FOREIGN KEY (tenant_id, product_id)
    REFERENCES products (tenant_id, id) ON DELETE RESTRICT,
  CONSTRAINT order_items_total_ck CHECK (
    line_total_minor = quantity * unit_price_minor - discount_minor AND line_total_minor >= 0)
);
CREATE INDEX order_items_product_idx ON order_items (tenant_id, product_id);
CREATE TRIGGER order_items_updated_at BEFORE UPDATE ON order_items
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
```

```sql
-- 0007_payments_partitioned.up.sql
CREATE TABLE payments (
  id                 bigint GENERATED ALWAYS AS IDENTITY,
  public_id          uuid        NOT NULL,                 -- UUIDv7 => created_at derivable
  tenant_id          bigint      NOT NULL REFERENCES tenants(id) ON DELETE RESTRICT,
  order_id           bigint      NOT NULL,
  kind               text        NOT NULL CHECK (kind IN ('charge','refund')),
  parent_payment_id  bigint,                               -- refund -> original charge
  parent_created_at  timestamptz,
  method             text        NOT NULL
                       CHECK (method IN ('card','mada','apple_pay','bank_transfer','cash','wallet')),
  provider           text        NOT NULL,
  provider_ref       text,
  status             text        NOT NULL
                       CHECK (status IN ('initiated','authorized','captured','succeeded','failed','voided')),
  amount_minor       bigint      NOT NULL CHECK (amount_minor > 0),
  currency           char(3)     NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  failure_code       text,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, created_at),
  CONSTRAINT payments_order_fk FOREIGN KEY (tenant_id, order_id)
    REFERENCES orders (tenant_id, id) ON DELETE RESTRICT,
  CONSTRAINT payments_refund_parent_ck CHECK ((kind = 'refund') = (parent_payment_id IS NOT NULL)),
  CONSTRAINT payments_parent_pair_ck   CHECK ((parent_payment_id IS NULL) = (parent_created_at IS NULL)),
  CONSTRAINT payments_failure_ck       CHECK (status <> 'failed' OR failure_code IS NOT NULL)
) PARTITION BY RANGE (created_at);

-- Partitioned indexes (created per partition automatically)
CREATE INDEX payments_order_idx    ON payments (tenant_id, order_id, created_at DESC);
CREATE INDEX payments_public_idx   ON payments (public_id);
CREATE INDEX payments_provider_idx ON payments (provider, provider_ref) WHERE provider_ref IS NOT NULL;
CREATE INDEX payments_recon_idx    ON payments (created_at) WHERE status IN ('initiated','authorized');
CREATE TRIGGER payments_updated_at BEFORE UPDATE ON payments
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

SELECT partman.create_parent(
  p_parent_table   => 'public.payments',
  p_control        => 'created_at',
  p_interval       => '1 month',
  p_premake        => 3,
  p_default_table  => true);
UPDATE partman.part_config
   SET retention = '24 months', retention_keep_table = true   -- DETACH, then archive
 WHERE parent_table = 'public.payments';
```

```sql
-- 0008_outbox_and_audit_partitioned.up.sql
CREATE TABLE outbox_events (
  id              bigint GENERATED ALWAYS AS IDENTITY,
  event_id        uuid        NOT NULL,          -- UUIDv7, dedup key downstream
  tenant_id       bigint      NOT NULL,
  aggregate_type  text        NOT NULL,          -- 'order','payment'
  aggregate_id    bigint      NOT NULL,
  event_type      text        NOT NULL,          -- 'order.placed','payment.failed'
  payload         jsonb       NOT NULL,
  occurred_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);
SELECT partman.create_parent('public.outbox_events', 'occurred_at', '1 day', p_premake => 7);
UPDATE partman.part_config SET retention = '7 days', retention_keep_table = false
 WHERE parent_table = 'public.outbox_events';

CREATE TABLE audit_logs (
  id             bigint GENERATED ALWAYS AS IDENTITY,
  tenant_id      bigint      NOT NULL,
  actor_user_id  bigint,                          -- NULL = system / job
  action         text        NOT NULL,            -- 'order.cancelled'
  subject_type   text        NOT NULL,
  subject_id     bigint,
  request_id     text,
  ip             inet,
  user_agent     text,
  changes        jsonb,
  created_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);
CREATE INDEX audit_subject_idx ON audit_logs (tenant_id, subject_type, subject_id, created_at DESC);
CREATE INDEX audit_actor_idx   ON audit_logs (tenant_id, actor_user_id, created_at DESC)
  WHERE actor_user_id IS NOT NULL;
SELECT partman.create_parent('public.audit_logs', 'created_at', '1 month', p_premake => 3);
UPDATE partman.part_config SET retention = '12 months', retention_keep_table = false
 WHERE parent_table = 'public.audit_logs';
```

```sql
-- 0009_framework_tables.up.sql
CREATE TABLE idempotency_keys (
  tenant_id        bigint      NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
  scope            text        NOT NULL,        -- 'api:orders.store', 'webhook:moyasar'
  key              text        NOT NULL CHECK (length(key) BETWEEN 8 AND 255),
  request_hash     bytea       NOT NULL,
  response_status  smallint,
  response_body    jsonb,
  locked_at        timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, scope, key)
);
CREATE INDEX idempotency_purge_idx ON idempotency_keys (created_at);   -- 48h purge job

CREATE TABLE failed_jobs (
  id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  uuid       uuid        NOT NULL UNIQUE,
  queue      text        NOT NULL,
  payload    jsonb       NOT NULL,
  exception  text        NOT NULL,
  failed_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX failed_jobs_recent_idx ON failed_jobs (failed_at DESC);
```

Every `.up.sql` has a matching `.down.sql` (reverse order `DROP ... CASCADE` guarded by `IF EXISTS`; partman configs removed with `partman.undo_partition` in dev only). Full down files ship in Section 4.

### 2.4 Index catalog (what each index serves)

| Index | Serves |
|---|---|
| `tenants_slug_uq` | Tenant resolution from subdomain on every request |
| `users_tenant_email_uq` | Login lookup; uniqueness among active users |
| `pat_user_idx`, `token_hash UNIQUE` | Token auth (hash lookup); "list my tokens" |
| `customers_tenant_list_idx` | Customer list, keyset `(created_at, id) < ($1,$2) LIMIT 50` |
| `customers_name_trgm_idx` | Search box `full_name ILIKE '%q%'` |
| `products_catalog_idx` (covering) | Catalog page by category, index-only scan |
| `products_tenant_sku_uq` | SKU lookup on order placement / import |
| `orders_tenant_list_idx` | Orders list (vertical slice), keyset by `placed_at, id` |
| `orders_tenant_customer_idx` | Customer detail: recent orders; also backs the composite FK |
| `orders_pending_sweep_idx` (partial) | Scheduler: cancel `pending` older than 30 min |
| `order_items_line_uq` | Order detail lines; backs FK cascade lookups |
| `order_items_product_idx` | FK `ON DELETE RESTRICT` check on products |
| `payments_order_idx` | Order detail: payments timeline |
| `payments_public_idx` + UUIDv7 range | `GET /payments/{public_id}`: app adds `created_at BETWEEN` from the UUIDv7 timestamp ±1 day → prunes to 1 partition |
| `payments_provider_idx` | Webhook lookup by provider reference |
| `payments_recon_idx` (partial) | Reconciliation job for stuck `initiated/authorized` |
| `audit_subject_idx` | "History of this record" panel |
| `audit_actor_idx` | "What did this user do" panel |
| `idempotency_purge_idx` | Purge job |

### 2.5 Partitioning & retention plan

| Table | Partition key | Granularity | PG retention | After retention | Why |
|---|---|---|---|---|---|
| payments | `created_at` | monthly | 24 months | **DETACH** → export to object storage (Parquet via `COPY` + archiver) → drop. ClickHouse keeps full history | Financial records; hot set small; detach is instant vs `DELETE` bloat |
| audit_logs | `created_at` | monthly | 12 months | DROP (CH TTL 5 yrs) | Append-only, queried only for recent history in-app |
| outbox_events | `occurred_at` | daily | 7 days | DROP | Only consumed through WAL; days are enough for replay |
| orders / order_items | not partitioned (v1) | | indefinite | | Access is by PK / tenant+time keyset; FK targets stay simple. Re-evaluate at > 200M rows (option: `HASH (tenant_id)`) |

Notes:
- No FK from refunds to their parent payment: a FK into a partitioned table blocks `DETACH PARTITION`. Integrity is enforced by the `payments_*_ck` checks + service-layer validation inside the refund transaction.
- `pg_partman` maintenance runs via `goisan schedule:run` (hourly), not pg_cron, so it shows up in app observability.
- Default partitions exist only as a safety net; an alert fires if they ever hold rows.

### 2.6 Kept in Postgres vs replicated to ClickHouse

| Table | Postgres role | Replicated? | Why |
|---|---|---|---|
| tenants, users, customers, products | Source of truth | Yes (CDC + nightly snapshot) → CH dimensions | Needed to slice metrics by tenant/channel/category/country |
| orders, order_items | Source of truth | Yes (CDC) → fact tables | Revenue, AOV, top products, funnel |
| payments | Source of truth (24-month hot) | Yes (CDC) → fact table, full history | Success rate, refunds, method/provider mix |
| outbox_events | Transport only (7 days) | Yes (Outbox router) → `fact_order_events` | Funnel and status-transition timing |
| audit_logs | Recent history (12 months) | Yes → 5-yr store | Compliance reporting, activity heatmaps |
| personal_access_tokens, idempotency_keys, failed_jobs, goisan_migrations | Operational | **No** | Secrets/ops data, no analytical value |
| users.password_hash, customer email/phone | | **Excluded columns** | PII minimisation: CH gets hashed `customer_key`, country, city only |

### 2.7 Queries that must NEVER hit Postgres (boundary, by name)

Each maps to a ClickHouse table/MV in Section 2:

1. **Q1 Revenue time series**: net revenue by day/week/month × tenant × currency.
2. **Q2 Top products**: top-N SKUs by revenue and units for a period.
3. **Q3 Order status funnel**: placed → paid → fulfilled conversion and time-to-pay.
4. **Q4 AOV & percentiles**: average and p50/p90/p99 order value.
5. **Q5 Payment success rate**: by method × provider × hour, with failure-code breakdown.
6. **Q6 Refund rate**: refunded amount / captured amount by period and product category.
7. **Q7 Customer cohorts & retention**: first-order month cohort × months since.
8. **Q8 Active customers**: distinct buyers per day/week/month (`uniq`).
9. **Q9 Channel / geography mix**: revenue by channel × country × city.
10. **Q10 Audit activity**: actions per user/action type over time (heatmap).

Also forbidden on Postgres: any total count for paginated lists (lists are keyset, totals come from CH or are omitted), and any "export all orders for a year" report (served from CH or the Parquet archive).

---

## 3. Decisions needed at Gate A

1. Domain: multi-tenant commerce/donations as assumed, or a different domain for the entity tables?
2. Payments hot retention in Postgres: 24 months OK, or a different legal retention?
3. Tenancy: shared schema with `tenant_id` + composite FKs (proposed) vs. schema-per-tenant.
4. Currency: minor-unit `bigint` per row with mixed currencies per tenant (proposed); FX normalisation handled in ClickHouse.
5. Orders unpartitioned in v1 (proposed) vs. partition now.

Once approved, Phase 1 delivers Section 2 (ClickHouse schema, codecs, MVs, query catalog with scan volumes and p95 targets).

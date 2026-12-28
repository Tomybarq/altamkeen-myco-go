# Section 4 — Migrations, Seeders & Synthetic Data Generation

## 4.1 Ordering rules (the database-first contract)

A deploy or a fresh environment applies artifacts in this fixed order (R8 in the design doc):

```
1. Postgres schema        goisan migrate              database/migrations/0001_*.up.sql
2. ClickHouse schema      goisan clickhouse:migrate   database/clickhouse/0001..0005_*.up.sql
3. Ingest pipeline        deploy/debezium/register.sh (CDC) + goisan ingest:run (batch ETL)
4. Seeders                goisan db:seed              (small fixtures, both stores)
                          goisan seed:big              (millions of rows, both stores)
```

Rules:

- A ClickHouse migration may reference only Postgres columns that already exist in a released Postgres migration.
- A CDC/Debezium table addition is always three steps in the same change set: Postgres `ALTER` → ClickHouse DDL (blocking-issue column with default) → `ALTER PUBLICATION` + staging MV.
- Seeders never create schema. They assume steps 1–2 succeeded and use the same constraints as production code paths.
- Rollback goes in reverse: application → seeders are not rolled back → pipeline pause → ClickHouse down migrations → Postgres down migrations.

## 4.2 Postgres migrations

Location: `database/migrations/<batch>_<sequence>_<name>.{up,down}.sql`, embedded into the binaries via `database/embed.go` (`//go:embed`).

| Version | Migration | Notes |
|---|---|---|
| `0001_0001` | extensions_and_helpers | `pgcrypto`, `set_updated_at()` trigger fn, `ensure_monthly_partitions()` |
| `0001_0002` | users_and_auth_tables | users + personal_access_tokens |
| `0001_0003` | organizations_tables | organizations + memberships |
| `0001_0004` | customers_table | |
| `0001_0005` | products_table | |
| `0001_0006` | orders_tables | orders + order_items (generated `line_total_minor`) |
| `0001_0007` | transactions_table | monthly RANGE partitions, calls `ensure_monthly_partitions('transactions', 24, 3)` |
| `0001_0008` | order_events_table | monthly partitions |
| `0001_0009` | audit_logs_table | monthly partitions |
| `0001_0010` | ops_tables | `failed_jobs`, `etl_watermarks` |

Migrator behavior (`internal/framework/migrator`):

- Tracking table `schema_migrations (version text PK, batch int, name text, applied_at timestamptz)`.
- One transaction per migration. Multi-statement files are executed whole through pgx's simple query protocol (function bodies with `$$ … $$` are not split).
- `goisan migrate` applies all pending files in a new batch; `goisan migrate:rollback --steps=N` rolls back whole batches in reverse; `goisan migrate:status` lists applied/pending.
- Idempotency: re-running `migrate` is a no-op; every DDL uses `IF NOT EXISTS` where the catalog allows it.
- Partition maintenance is not a migration: `goisan db:ensure-partitions --back=1 --ahead=3` runs daily (scheduler 00:05 UTC) and calls `ensure_monthly_partitions()` for `transactions`, `order_events`, `audit_logs`. No `DEFAULT` partition exists on purpose — an insert outside the range must fail loudly rather than land in a catch-all.
- Rollback safety: down migrations for parent tables drop children first (`order_items` → `orders`); `DROP TABLE … CASCADE` is never used. Partitioned parents drop all partitions.

## 4.3 ClickHouse migrations

Location: `database/clickhouse/0001…0005_{up,down}.sql`, embedded, applied by `goisan clickhouse:migrate` using `analytics.schema_migrations`.

| Version | File | Creates |
|---|---|---|
| `0001` | create_database | `analytics` database |
| `0002` | create_dim_tables | `dim_organizations`, `dim_customers`, `dim_products` |
| `0003` | create_fact_tables | `orders`, `order_items`, `transactions`, `order_events` |
| `0004` | create_materialized_views | `mv_daily_revenue`, `mv_product_sales_daily`, `mv_customer_lifetime`, `mv_order_events_daily` |
| `0005` | create_kafka_ingest | `ingest_dlq`, `kafka_*`, `mv_dlq_*`, `mv_ingest_*` |

Schema-change safety notes:

- Statements are split on `;\n` boundaries by a quote/`$$`-aware splitter and executed one by one; a migration is recorded only after every statement succeeded.
- **Additive changes** (`ADD COLUMN … DEFAULT …`) are online in ClickHouse. Never rename or retype a column in place: add the new column with a default → dual-write via MV/ingest → backfill → drop the old column in a later migration.
- **Materialized view changes** are not applied retroactively: `DROP VIEW` + `CREATE VIEW` is required, and the new view only accumulates rows inserted after creation. For rollups, the down/up pair must be followed by a backfill (`goisan ingest:backfill` or `INSERT INTO mv SELECT … FROM facts`).
- Changing `ORDER BY`/`PARTITION BY` requires a new table + `INSERT INTO … SELECT` + `EXCHANGE TABLES`.
- `goisan clickhouse:migrate --dry-run` prints pending files and SQL without executing.

## 4.4 Seeders & factories (`internal/seeder`)

Seeders use the same IDs in both stores so that Postgres and ClickHouse rows are join-consistent and benchmark fixtures are reproducible (RNG is seeded with a constant).

**Small seed (`goisan db:seed`)** — deterministic fixtures for local dev and feature tests:

| Entity | Volume | Notes |
|---|---|---|
| organizations | 2 | `altamkeen` (USD), `altamkeen-eu` (EUR) |
| users + memberships | 3 | `admin@myco.local` / `manager@myco.local` / `member@myco.local`, password `password` (bcrypt), role owner/admin/member |
| customers | 60 | countries from a fixed list, ~10% blocked |
| products | 24 | 6 categories, prices 5.00–499.00 |
| orders + order_items | 120 | last 60 days, statuses weighted: pending 10%, paid 55%, fulfilled 25%, cancelled 6%, refunded 4% |
| transactions | ~115 | payment for paid/fulfilled, refunds for refunded, mixed providers/statuses |
| order_events | ~300 | created / paid / fulfilled / cancelled / refunded |
| audit_logs | 20 | sample rows |

The seeder writes Postgres through repositories within transactions and writes ClickHouse through `internal/ingest` batch loaders for the same rows; because MVs are insert-triggered, rollups populate themselves.

**Factories** (`internal/seeder/factories.go`): plain Go constructors with options — `NewCustomer(rng, orgID, i)`, `NewProduct(rng, orgID, i)`, `NewOrder(...)` — no reflection, shared by small and big seeders.

## 4.5 Millions-of-rows synthetic generator (`goisan seed:big`)

Target profile (defaults): **2,000,000 orders, ~5,000,000 order_items, 2,400,000 transactions, 5,000,000 order_events**, 8 organizations, 200,000 customers, 40,000 products, across the last 24 months — loaded into **both** Postgres and ClickHouse.

```bash
goisan seed:big \
  --orders=2000000 --orgs=8 --customers=200000 --products=40000 \
  --months=24 --batch=50000 --scale=1.0
```

`--scale` multiplies every volume (CI uses `--scale=0.05` → 100k orders, ~720k rows, still exercising compression and pruning). `MYCO_SEED_BIG_SCALE` env var is honored.

Distribution:

| Dimension | Distribution |
|---|---|
| Order time | uniform over 24 months, hourly/weekly seasonality (business hours ×3, weekend ×0.7) |
| Organization | Zipf-like: org 1 ≈ 35%, org 2 ≈ 20%, tail over the rest |
| Customer | Zipf over org's customers (top 5% of customers generate ~40% of orders) |
| Order items | 1 + Poisson(1.5), capped 8; products Zipf within category; quantities 1–5 (90% 1–2) |
| Order status | pending 4%, paid 50%, fulfilled 40%, cancelled 3%, refunded 3% |
| Money | product price log-normal 5.00–999.00, discount 0–15%, tax 0–10% |
| Transactions | payment for paid/fulfilled (95% succeeded, 5% failed), refunds for refunded, provider Zipf over `stripe/paypal/adyen/tap/checkout` |
| Events | 2–4 per order, matching lifecycle transitions |

Loading mechanics:

- **Postgres**: native `pgx.CopyFrom` in batches (`--batch` rows per COPY per table), explicit identity values, tables loaded in FK order: organizations → users/memberships → customers → products → orders → order_items → transactions → order_events. Monthly partitions already exist for the full 24-month window (run `goisan db:ensure-partitions --back=24 --ahead=3` first; the generator checks and fails early if a month partition is missing).
- **ClickHouse**: native batch insert (`PrepareBatch`) per chunk, same rows generated in the same pass. `_version = 0` for seeded fact rows so any later CDC row (LSN > 0) wins; dims use `_version = updated_at` epoch millis. Insert order: dims → transactions → order_items → order_events → orders, so MVs over append-only facts aggregate exactly the seeded rows.
- Checkpointing: progress logged every 10 batches (rows/sec, elapsed). The generator is deterministic given `--seed=1`.

## 4.6 Loading & benchmarking procedure

```bash
# 1. schema
goisan migrate
goisan clickhouse:migrate
goisan db:ensure-partitions --back=24 --ahead=3
# 2. small seed (optional, dev)
goisan db:seed
# 3. big seed into both stores
goisan seed:big --scale=1.0
# 4. run the aggregation catalog Q1–Q11 against ClickHouse
goisan bench:queries --org=1 --days=30 --iterations=20 --warmup=3
# 5. compression report (bytes on disk vs logical)
goisan bench:queries --compression
```

`bench:queries` reports per-query p50/p95/p99 latency against the p95 budgets in `docs/02-columnar-schema.md`, plus ClickHouse `system.parts` logical vs compressed bytes per fact table. It exits non-zero if any p95 exceeds its budget, so CI fails on regressions.

## 4.7 Reconciliation & drift checks

- `goisan ingest:reconcile --day=YYYY-MM-DD` compares, per organization: `count(*)`, `sum(total_minor)` of paid/fulfilled orders in Postgres vs `analytics.orders FINAL`; and transactions count/sum vs `mv_daily_revenue`. It also re-syncs dimensions whose `updated_at` moved.
- Any mismatch increments `myco_reconcile_mismatch_total{table}` and triggers `ingest:backfill` for the affected day.
- Expected steady-state mismatch: 0; alert pages on ≥ 1 (docs/03 §3.4).

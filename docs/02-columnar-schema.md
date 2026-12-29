# Section 2 — Columnar Analytics Store (ClickHouse 24)

> **Normative DDL:** `database/migrations/clickhouse/*.up.sql` (frozen v1, see DB-DESIGN-v1-FROZEN.md).
> **Database:** `analytics`. **Port:** `app/contracts.AnalyticsRepository`. Nothing in this schema is ever queried from Postgres.

## 2.1 Design rules

1. **Sorting key = query predicate order.** Every table's `ORDER BY` starts with `organization_id` (all queries are tenant-scoped), then the time column (almost all queries have a date range → granule pruning), then the entity id for group-by locality.
2. **Partition key = coarse time predicate.** Monthly `toYYYYMM(<time>)` for facts. Partitions make TTL drops cheap (`DROP PARTITION`) and pruning effective for range queries. Never partition by a high-cardinality key (dimensions are unpartitioned).
3. **Low-cardinality columns → `LowCardinality(String)`** (`status`, `currency`, `kind`, `provider`, `event_type`, `country`, `category`, `plan`). Dictionary-encoded per granule, `ZSTD(1)`.
4. **Mutable entities = `ReplacingMergeTree(_version, is_deleted)`.** `_version` = Postgres LSN (CDC) or `updated_at` epoch millis (batch). Dedup happens on merge; readers use `FINAL` (orders snapshots) or aggregate MVs built from append-only facts.
5. **Append-only facts feed incremental MVs.** `transactions`, `order_items`, `order_events` are insert-only, so `AggregatingMergeTree` MVs are exact with no compensation logic.
6. **Denormalization:** facts carry their own tenant/currency/time/amount keys. Dimension attributes (`product.name/category`, `customer.country`) are `JOIN`ed at query time against small `dim_*` tables (loaded into memory, < a few MB). No fact-table enrichment at ingest, so dimension changes never rewrite facts.
7. **Date vs DateTime64:** `DateTime64(3,'UTC')` for event instants (ms precision, matches `TIMESTAMPTZ`); `Date` for pre-aggregated day buckets in MVs (`toDate`), which compresses to 2 bytes/day and is all dashboards need.
8. **No `Nullable` in sort keys.** Nullable columns (`deleted_at`) are not part of `ORDER BY`; `TZ`-safe timestamps are parsed as UTC.

## 2.2 Fact & dimension tables

### `analytics.orders` — order snapshot (1 row per order version)

| Column | Type | Codec | Why |
|---|---|---|---|
| `organization_id` | `UInt64` | `ZSTD(1)` | sort key #1; tenant pruning |
| `order_id` | `UInt64` | `ZSTD(1)` | sort key #3; dedup identity |
| `public_id` | `UUID` | default(LZ4) | API/debug joins, not filtered |
| `customer_id` | `UInt64` | `ZSTD(1)` | join to `dim_customers`, LTV by order |
| `number` | `String` | `ZSTD(1)` | display only |
| `status` | `LowCardinality(String)` | `ZSTD(1)` | high repetition (5 values) |
| `currency` | `LowCardinality(FixedString(3))` | default | 3 chars, dictionary |
| `subtotal_minor`, `discount_minor`, `tax_minor`, `total_minor` | `Int64` | `Delta(8), ZSTD(1)` | correlated, small deltas between adjacent rows |
| `placed_at` | `DateTime64(3,'UTC')` | `DoubleDelta, ZSTD(1)` | sort key #2; near-monotonic timestamps compress ~10× |
| `created_at`, `updated_at` | `DateTime64(3,'UTC')` | `DoubleDelta, ZSTD(1)` | audit/ETL |
| `deleted_at` | `DateTime64(3,'UTC')` | `DoubleDelta, ZSTD(1)` | epoch 0 = not deleted |
| `is_deleted` | `UInt8` | default | `ReplacingMergeTree` delete marker |
| `_version` | `UInt64` | `Delta(8), ZSTD(1)` | LSN, monotonic per partition |

```sql
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(placed_at)
ORDER BY (organization_id, placed_at, order_id)
TTL placed_at + INTERVAL 36 MONTH
```

- `ORDER BY` justification: Q3/Q4/Q8 filter `organization_id = ? AND placed_at BETWEEN a AND b`; `order_id` only sorts ties for dedup (an order's `placed_at` never changes).
- `PARTITION BY toYYYYMM(placed_at)`: 90% of reads are "last 7/30/90 days"; partition pruning removes 33 of 36 partitions.
- `TTL`: 36 months of order history online; retained longer in Postgres.

### `analytics.order_items` — immutable order lines (CDC of `order_items`)

Columns: `organization_id UInt64`, `order_item_id UInt64`, `order_id UInt64`, `product_id UInt64`, `quantity UInt16`, `unit_price_minor Int64`, `line_total_minor Int64`, `created_at/updated_at DateTime64(3)`, `is_deleted UInt8`, `_version UInt64`.

```sql
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(created_at)
ORDER BY (organization_id, created_at, product_id, order_id, order_item_id)
TTL created_at + INTERVAL 36 MONTH
```

- `product_id` before `order_id` so Q2 (`GROUP BY product_id` per day) scans a contiguous range per product.
- `line_total_minor` stored (already generated in Postgres) — avoids multiply in the MV.
- `quantity` is `UInt16` (Postgres `integer CHECK > 0`; max order line is bounded well below 65535).

### `analytics.transactions` — append-only ledger (CDC of `transactions`)

Columns: `organization_id UInt64`, `transaction_id UInt64`, `order_id UInt64`, `customer_id UInt64`, `kind LowCardinality(String)`, `status LowCardinality(String)`, `provider LowCardinality(String)`, `currency LowCardinality(FixedString(3))`, `amount_minor Int64`, `occurred_at/created_at/deleted_at DateTime64(3)`, `is_deleted UInt8`, `_version UInt64`.

```sql
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(occurred_at)
ORDER BY (organization_id, occurred_at, transaction_id)
TTL occurred_at + INTERVAL 36 MONTH
```

`amount_minor` is always positive; direction comes from `kind`. `kind/status/provider` are the group-by axes of Q6 and fit in a few bytes per row via `LowCardinality`.

### `analytics.order_events` — domain event log (CDC of `order_events`)

Columns: `organization_id UInt64`, `event_id UInt64`, `order_id UInt64`, `actor_user_id UInt64` (0 = null), `event_type LowCardinality(String)`, `payload String` (JSON, `ZSTD(3)`), `occurred_at DateTime64(3)`, `is_deleted UInt8`, `_version UInt64`.

```sql
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(occurred_at)
ORDER BY (organization_id, occurred_at, event_id)
TTL occurred_at + INTERVAL 12 MONTH
```

`payload` is high-entropy JSON → `ZSTD(3)` (not LZ4) and not part of any sort key. 12-month TTL because the event stream is the rawest, highest-volume data; the funnel rollup (`mv_order_events_daily`, 13 months) outlives it.

### Dimensions (`ReplacingMergeTree(_version, is_deleted)`, unpartitioned, no TTL)

| Table | Sort key | Columns |
|---|---|---|
| `analytics.dim_organizations` | `organization_id` | name, slug, plan, created_at, updated_at, is_deleted, _version |
| `analytics.dim_customers` | `(organization_id, customer_id)` | name, country `LowCardinality(FixedString(2))`, status, created_at, updated_at, is_deleted, _version — **no email (PII stripped)** |
| `analytics.dim_products` | `(organization_id, product_id)` | sku, name, category `LowCardinality(String)`, unit_price_minor, currency, is_active, created_at, updated_at, is_deleted, _version |

Dimensions are written by batch ETL every 5 minutes with `_version = toUnixTimestamp64Milli(updated_at)`.

## 2.3 Compression strategy (codec decision table)

| Column semantics | Example | Codec | Expected ratio |
|---|---|---|---|
| Timestamps, near-monotonic within part | `placed_at`, `occurred_at`, `created_at` | `DoubleDelta, ZSTD(1)` | 8–15× |
| Monotonic ids / versions (LSN) | `_version` | `Delta(8), ZSTD(1)` | 15–30× |
| Correlated integers (money, small ranges) | `total_minor`, `amount_minor` | `Delta(8), ZSTD(1)` | 4–8× |
| Small enums / dictionary-able strings | `status`, `currency`, `kind`, `provider`, `country` | `LowCardinality(...)`, `ZSTD(1)` | 10–30× |
| Tenant / entity ids (low delta) | `organization_id`, `order_id`, `customer_id` | `ZSTD(1)` | 3–6× |
| Short labels | `number`, `sku` | `ZSTD(1)` | 2–4× |
| Long repeats | `name`, `category` | `ZSTD(1)` | 4–8× |
| High-entropy JSON blobs | `payload` | `ZSTD(3)` | 3–6× (slower, higher ratio than LZ4) |
| Raw message / error text | `ingest_dlq.raw/error` | `ZSTD(1)` | 3–5× |
| Bit flags | `is_deleted`, `is_active` | default (`LZ4`) | ~100× (runs of zeros) |

Expected weighted result on `analytics.orders` (≈ 40 logical bytes/row after encoding): **6–10× on disk**. Benchmarked by `goisan bench:queries` against the 2M-order seed (`system.parts.data_compressed_bytes` vs `data_uncompressed_bytes`).

## 2.4 Materialized views (incremental, refresh = insert-time)

All MVs are `AggregatingMergeTree` with `-State` functions; reads merge with `-Merge`. Refresh is **incremental on every insert** into the source table (including inserts arriving from CDC) — no scheduled rebuild, no query-time scans of raw facts for these aggregates.

| MV | Source (append-only) | Sort key | Measures (states) | Serves | TTL |
|---|---|---|---|---|---|
| `mv_daily_revenue` | `transactions` | `(organization_id, day, currency, kind, status, provider)` | `countState()`, `sumState(amount_minor)` | Q1 revenue trend, Q6 payment health, Q9 12-month rollup | 25 mo |
| `mv_product_sales_daily` | `order_items` | `(organization_id, day, product_id)` | `countState()`, `sumState(quantity)`, `sumState(line_total_minor)` | Q2 top products | 25 mo |
| `mv_customer_lifetime` | `transactions` | `(organization_id, customer_id, kind)` | `countState()`, `sumState(amount_minor)`, `minState(day)`, `maxState(day)` | Q7 LTV leaderboard, Q10 repeat rate | none |
| `mv_order_events_daily` | `order_events` | `(organization_id, day, event_type)` | `countState()` | Q3 lifecycle funnel | 13 mo |

Why MVs only over append-only facts: an MV over `ReplacingMergeTree` with updates (e.g. `orders.status`) would double-count on every update. Mutable order state is therefore queried from `analytics.orders FINAL` (Q3 snapshot, Q4 AOV, Q8 hourly heatmap), which ClickHouse 24 optimizes with `do_not_merge_across_partitions_select_final=1`.

**Eventual-consistency note:** an MV over `order_items` counts lines of orders that may later be cancelled. Cancellations are < 1% and the nightly reconciliation (`goisan ingest:reconcile`) recomputes the last 3 days of `mv_product_sales_daily` from `order_items FINAL ⋈ orders FINAL`; dashboards label product sales as "booked".

Expected latency: MV queries scan 100–3,000 merged rows instead of millions → **p95 < 40 ms**.

## 2.5 Aggregation query catalog (ClickHouse SQL)

Volumes assume the `seed:big` dataset: 2,000,000 orders / 5,000,000 order_items / 2,400,000 transactions / 5,000,000 events over 24 months, 8 organizations, ~40k products, ~200k customers.

**Q1 — Daily net revenue trend (last N days)** · scans `mv_daily_revenue` (~2–5k rows for 30d/1 org) · p95 **< 30 ms**

```sql
SELECT day, kind, status, sumMerge(amount_sum) AS amount_minor
FROM analytics.mv_daily_revenue
WHERE organization_id = {org:UInt64}
  AND day BETWEEN {from:Date} AND {to:Date}
  AND currency = {currency:FixedString(3)}
GROUP BY day, kind, status
ORDER BY day, kind, status;
-- net(daily) = amount(kind='payment', status='succeeded') - amount(kind='refund', status='succeeded'); pivoted in Go.
```

> MVs store plain `-State` aggregates (no `-If` combinators): conditional splits are expressed as key columns and a `WHERE` (sort-key prefix), which keeps the merge functions simple and index-friendly.

**Q2 — Top 10 products by revenue (last 30 days)** · scans `mv_product_sales_daily` (~5–20k rows) + `dim_products` (in-memory) · p95 **< 60 ms**

```sql
SELECT p.product_id, p.name, p.category,
       sumMerge(s.revenue_sum) AS revenue_minor,
       sumMerge(s.units_sold)  AS units
FROM analytics.mv_product_sales_daily AS s
JOIN analytics.dim_products AS p FINAL
  ON p.organization_id = s.organization_id AND p.product_id = s.product_id
WHERE s.organization_id = {org:UInt64}
  AND s.day BETWEEN {from:Date} AND {to:Date}
GROUP BY p.product_id, p.name, p.category
ORDER BY revenue_minor DESC
LIMIT 10;
```

**Q3 — Order status snapshot breakdown (last 30 days)** · `analytics.orders FINAL` with partition pruning (~60k rows/org/30d) · p95 **< 120 ms**

```sql
SELECT status, count() AS orders, sum(total_minor) AS booked_minor
FROM analytics.orders FINAL
WHERE organization_id = {org:UInt64}
  AND placed_at >= {from:DateTime64(3)} AND placed_at < {to:DateTime64(3)}
  AND is_deleted = 0
GROUP BY status
ORDER BY booked_minor DESC;
```

**Q4 — AOV and order count by day (last 30 days)** · `analytics.orders FINAL` · p95 **< 150 ms**

```sql
SELECT toDate(placed_at) AS day,
       count()                    AS orders,
       round(avg(total_minor), 0) AS aov_minor,
       sum(total_minor)           AS gmv_minor
FROM analytics.orders FINAL
WHERE organization_id = {org:UInt64}
  AND placed_at >= {from:DateTime64(3)} AND placed_at < {to:DateTime64(3)}
  AND status IN ('paid', 'fulfilled')
  AND is_deleted = 0
GROUP BY day ORDER BY day;
```

**Q5 — Revenue by customer country (last 90 days)** · `analytics.orders FINAL ⋈ dim_customers` · p95 **< 120 ms**

```sql
SELECT c.country, count() AS orders, sum(o.total_minor) AS revenue_minor
FROM analytics.orders FINAL AS o
JOIN analytics.dim_customers AS c FINAL
  ON c.organization_id = o.organization_id AND c.customer_id = o.customer_id
WHERE o.organization_id = {org:UInt64}
  AND o.placed_at >= {from:DateTime64(3)} AND o.placed_at < {to:DateTime64(3)}
  AND o.status IN ('paid', 'fulfilled') AND o.is_deleted = 0
GROUP BY c.country
ORDER BY revenue_minor DESC
LIMIT 20;
```

**Q6 — Payment health by provider (last 30 days)** · `mv_daily_revenue` (~1k rows) · p95 **< 25 ms**

```sql
SELECT provider, status, kind,
       sum(countMerge(tx_count))  AS txns,
       sum(sumMerge(amount_sum))  AS amount_minor
FROM analytics.mv_daily_revenue
WHERE organization_id = {org:UInt64}
  AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY provider, status, kind
ORDER BY provider, kind, status;
```

**Q7 — Customer LTV leaderboard (top 20)** · `mv_customer_lifetime` (~50–200k groups) + `dim_customers` · p95 **< 80 ms**

```sql
SELECT l.customer_id, c.name, c.country, l.kind,
       sumMerge(l.amount_sum) AS amount_minor,
       sumMerge(l.tx_count)   AS txns,
       minMerge(l.first_day)  AS first_day,
       maxMerge(l.last_day)   AS last_day
FROM analytics.mv_customer_lifetime AS l
JOIN analytics.dim_customers AS c FINAL
  ON c.organization_id = l.organization_id AND c.customer_id = l.customer_id
WHERE l.organization_id = {org:UInt64}
  AND l.kind IN ('payment', 'refund')
GROUP BY l.customer_id, c.name, c.country, l.kind
ORDER BY amount_minor DESC
LIMIT 40;
-- Go ranks by (paid - refunded) per customer, then takes top 20.
```

**Q8 — Hourly order volume heatmap (last 7 days)** · `analytics.orders FINAL` (partition-pruned, ~15k rows/org) · p95 **< 150 ms**

```sql
SELECT toDayOfWeek(placed_at) AS dow,
       toHour(placed_at)      AS hour,
       count()                AS orders
FROM analytics.orders FINAL
WHERE organization_id = {org:UInt64}
  AND placed_at >= now() - INTERVAL 7 DAY
  AND is_deleted = 0
GROUP BY dow, hour
ORDER BY dow, hour;
```

**Q9 — 12-month revenue rollup by month** · `mv_daily_revenue` (~360 rows) · p95 **< 25 ms**

```sql
SELECT toStartOfMonth(day) AS month, kind, status,
       sumMerge(amount_sum) AS amount_minor
FROM analytics.mv_daily_revenue
WHERE organization_id = {org:UInt64} AND day >= today() - INTERVAL 12 MONTH
GROUP BY month, kind, status
ORDER BY month, kind, status;
```

**Q10 — Repeat-purchase rate** · `mv_customer_lifetime` (merged per customer) · p95 **< 60 ms**

```sql
SELECT countIf(orders >= 2) / count() AS repeat_rate, count() AS customers
FROM (
    SELECT customer_id, sumMerge(tx_count) AS orders
    FROM analytics.mv_customer_lifetime
    WHERE organization_id = {org:UInt64} AND kind = 'payment'
    GROUP BY customer_id
    HAVING orders > 0
);
```
**Q11 — Lifecycle funnel (30 days)** · `mv_order_events_daily` (~150 rows) · p95 **< 20 ms**

```sql
SELECT event_type, sum(countMerge(event_count)) AS events
FROM analytics.mv_order_events_daily
WHERE organization_id = {org:UInt64} AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY event_type ORDER BY events DESC;
```

## 2.6 Ingest tables

`analytics.kafka_orders`, `kafka_order_items`, `kafka_transactions`, `kafka_order_events` (`ENGINE = Kafka`, `JSONEachRow`, `kafka_handle_error_mode='stream'`) stage raw Debezium JSON; `mv_ingest_*` parse timestamps (`parseDateTime64BestEffort(s, 3, 'UTC')`), map `__deleted → is_deleted`, `__lsn → _version`, and write to the fact tables; `mv_dlq_*` route parse failures to `analytics.ingest_dlq` (30-day TTL).

## 2.7 Query-time rules enforced in the repository

- Every query takes `organization_id` as a bound parameter — never interpolated — and is guarded by `analytics.ErrTenantRequired` if zero.
- Time ranges use half-open `[from, to)` on `DateTime64(3)` or inclusive `BETWEEN` on `Date` (MVs).
- All identifiers are compile-time constants in `internal/analytics/clickhouse/queries.go`; values are always placeholders (`{name:Type}`).
- `FINAL` is only used on `ReplacingMergeTree` snapshot reads (orders, dims), never on MVs.
- Query timeout: 5s (`context.WithTimeout`), enforced per request; slow-query metric `myco_analytics_query_duration_seconds{query}`.

## 2.8 Snowflake alternative (if ClickHouse is not an option)

| ClickHouse concept | Snowflake equivalent |
|---|---|
| `ReplacingMergeTree(_version, is_deleted)` | `MERGE INTO ... USING (SELECT ... QUALIFY ROW_NUMBER() OVER (PARTITION BY id ORDER BY _version DESC) = 1)` on a 5-min stream task |
| `ORDER BY (organization_id, placed_at, order_id)` | `CLUSTER BY (organization_id, to_date(placed_at), order_id)` on order_items/orders/transactions |
| `PARTITION BY toYYYYMM(...)` + TTL | `ALTER TABLE ... SET DATA_RETENTION_TIME_IN_DAYS` + scheduled `DELETE WHERE placed_at < ...` (or time-travel expiry) |
| Codecs / MVs | Automatic micro-partition compression; `MATERIALIZED VIEW` (enterprise) or Dynamic Tables (`TARGET_LAG='1 minute'`) |
| Kafka engine ingest | Snowpipe Streaming SDK (Go) or Kafka connector |

**Warehouse sizing & cost guardrails**

| Workload | Warehouse | Size | Auto-suspend | Notes |
|---|---|---|---|---|
| Dashboard queries (Q1–Q11) | `WH_ANALYTICS` | X-Small, multi-cluster (max 2) | 60 s | Result cache serves identical 24h queries at 0 credits |
| Batch dim load | `WH_ETL` | X-Small | 60 s | ≤ 5 min cadence |
| Backfill/reconcile | `WH_ETL` | Medium, only during backfill | 60 s | Statement timeout 15 min, `STATEMENT_TIMEOUT_IN_SECONDS=900` |

Guardrails: `RESOURCE_MONITOR` at 80% suspends `WH_ETL`; every warehouse `AUTO_SUSPEND = 60`; no `2X-Large+`; `QUERY_TAG` carries `org_id` and query id for cost attribution; max 2 clusters on `WH_ANALYTICS`. Budget alarm at $300/month notifies + suspends non-prod.

# Section 3 — Ingest Pipeline (PostgreSQL → ClickHouse)

Two paths, chosen per table by volume and freshness need (ADR-04):

- **CDC path** — Debezium → Kafka → ClickHouse `Kafka` engine → transform MV → `ReplacingMergeTree` fact table, plus chained `AggregatingMergeTree` MVs. Freshness ≤ 5 s.
- **Batch ETL path** — Go worker (`goisan ingest:run`) with watermarks, for dimensions and reconciliation. Freshness ≤ 5 min.

```
Postgres WAL (pgoutput)
   │  slot: debezium_myco · publication: myco_cdc_pub
   ▼
Debezium PostgresConnector (Kafka Connect)
   │  topics: cdc.public.orders | order_items | transactions | order_events | customers | products | organizations
   ▼
ClickHouse Kafka engine staging (analytics.kafka_*)  ──parse error──► analytics.ingest_dlq
   │  mv_ingest_*  (parse timestamps, __deleted → is_deleted, __lsn → _version)
   ▼
analytics.orders / order_items / transactions / order_events  (ReplacingMergeTree)
   │  incremental AggregatingMergeTree MVs (mv_daily_revenue, mv_product_sales_daily, mv_customer_lifetime, mv_order_events_daily)
   ▼
AnalyticsRepository queries (dashboards, APIs)

Go batch worker (goisan ingest:run, every 5 min)
   Postgres: customers, products, organizations  WHERE updated_at > watermark
   ──► ClickHouse dim_customers / dim_products / dim_organizations  (ReplacingMergeTree, _version = updated_at ms)
   Postgres: etl_watermarks (pipeline PK → last_value, last_id)
```

## 3.1 Postgres prerequisites (CDC)

```sql
-- In postgresql.conf: wal_level = logical, max_replication_slots = 10, max_wal_senders = 10
CREATE ROLE myco_cdc LOGIN REPLICATION PASSWORD '...';
GRANT USAGE ON SCHEMA public TO myco_cdc;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO myco_cdc;

CREATE PUBLICATION myco_cdc_pub FOR TABLE
    public.orders, public.order_items, public.transactions, public.order_events,
    public.customers, public.products, public.organizations;
```

Slot `debezium_myco` is created by the connector (`slot.name`). `heartbeat.interval.ms=10000` + `heartbeat.action.query` advances the slot's `confirmed_flush_lsn` during idle periods so `pg_wal` does not grow and lag is measurable (`pg_replication_slots.wal_status`, lag bytes).

**Important:** `REPLICA IDENTITY` for `orders`, `order_items`, `customers`, `products`, `organizations`, `transactions` stays `DEFAULT` (PK). For partitioned tables (`transactions`, `order_events`), `pgoutput` emits the row with its partition's values and `publication` propagates from the parent — Debezium handles partitioned tables transparently.

**Permissions for DDL changes:** new tables are not auto-added; `table.include.list` + `ALTER PUBLICATION ... ADD TABLE` + connector restart is a deliberate ops step (schema-drift policy, §3.5).

## 3.2 CDC specification

| Aspect | Decision |
|---|---|
| Connector | `io.debezium.connector.postgresql.PostgresConnector`, 2 tasks (one per table group; Kafka Connect distributes partitions) |
| Config file | `deploy/debezium/connector-postgres.json` (secrets injected via `${file:...}`, never committed) |
| Topic naming | `topic.prefix=cdc` → `cdc.public.orders`, `cdc.public.order_items`, `cdc.public.transactions`, `cdc.public.order_events` (facts), `cdc.public.{customers,products,organizations}` (not consumed by ClickHouse — dims use batch) |
| Key | `id` (Postgres PK) — Kafka partition ordering is per aggregate identity |
| Value format | **JSON, `schemas.enable=false`** — decision: no Confluent Schema Registry dependency for a single-consumer pipeline; ClickHouse `JSONEachRow` consumes directly. Trade-off: weaker compile-time schema guarantees → replaced by contract tests (`tests/ingest_contract_test.go`) + DLQ + additive-only evolution policy |
| Unwrap | `ExtractNewRecordState`, `delete.handling.mode=rewrite` (`__deleted: "true"`), `add.fields=lsn` (`__lsn`), `drop.tombstones=true` |
| Time encoding | `time.precision.mode=connect` → ISO-8601 strings; parsed in ClickHouse (`parseDateTime64BestEffort(s, 3, 'UTC')`) |
| Snapshot | `initial` on first start (consistent snapshot with `locking.mode=minimal`); incremental snapshot for large tables via `signal.data.collection` is documented as the backfill procedure |
| Delete semantics | soft delete = UPDATE with `deleted_at` (normal update, `is_deleted=0` in CH, `deleted_at` populated); hard delete = `__deleted=true` → `is_deleted=1` tombstone in CH |
| Delivery semantics | **at-least-once**. Debezium retries/restarts can re-emit events. Outbox not needed: WAL is the log |
| Consumer | ClickHouse Kafka engine (`kafka_group_name=ch_analytics_<table>`, `kafka_num_consumers=2`, `kafka_handle_error_mode='stream'`) — offsets committed on block insert, at-least-once |
| Dedup | `ReplacingMergeTree(_version, is_deleted)` with `_version = __lsn`. Replays produce identical/older LSN rows that lose the merge. Read side: `FINAL` on snapshot reads; MVs are over immutable inserts (fact rows are never updated after insert except status of orders which is **not** in any MV — see §3.6) |
| Ordering | per Kafka partition (= per `id`). Cross-table ordering is **not** guaranteed; no dashboard joins across tables at sub-second granularity |
| Exactly-once | **not claimed.** We guarantee *effectively-once reads*: idempotent writes (LSN version) + `FINAL`/MV semantics. Crash between ClickHouse insert and Kafka offset commit → duplicate block → deduped by version |

### ClickHouse settings that matter

```sql
-- on analytics.kafka_* tables:
kafka_format = 'JSONEachRow'
kafka_handle_error_mode = 'stream'          -- _error / _raw_message virtual columns → ingest_dlq
kafka_max_block_size = 65536                 -- larger blocks = fewer parts
-- server profile (default user):
input_format_skip_unknown_fields = 1         -- additive Postgres columns never break ingestion
insert_deduplicate = 1                       -- block-level dedup for identical retried Kafka blocks
```

## 3.3 Batch ETL specification (dimensions + reconcile + backfill)

Implementation: `internal/ingest` (worker) driven by `goisan ingest:run [--once]` and by the scheduler every 5 minutes.

| Pipeline | Source (Postgres read query) | Target | Mode | Watermark |
|---|---|---|---|---|
| `dim_customers` | `SELECT id, organization_id, name, country, status, created_at, updated_at, deleted_at FROM customers WHERE (updated_at, id) > ($1, $2) ORDER BY updated_at, id LIMIT 5000` | `analytics.dim_customers` | incremental, keyset by `(updated_at, id)` | `etl_watermarks.pipeline='dim_customers'` (`last_value` = last `updated_at`, `last_id` = last `id`) |
| `dim_products` | same shape on `products` (sku, name, category, unit_price_minor, currency, is_active) | `analytics.dim_products` | incremental | `dim_products` |
| `dim_organizations` | same shape on `organizations` | `analytics.dim_organizations` | incremental | `dim_organizations` |
| `orders_backfill` | `SELECT ... FROM orders WHERE placed_at >= $1 AND placed_at < $2 ORDER BY placed_at, id` | `analytics.orders` | full-load by month, `_version = 0` (loses to CDC LSN>0? **no**: use `_version = uuid`-less `toUInt64(toUnixTimestamp64Milli(updated_at))` << LSN — see note) | none (range args) |
| `order_items_backfill` | by `created_at` month | `analytics.order_items` | full-load by month | none |
| `transactions_backfill` | by `occurred_at` month | `analytics.transactions` | full-load by month | none |
| `reconcile_daily` | verify counts/sums per day, Postgres (single-day scan) vs ClickHouse MV (single-day) | alerts only + repairs gaps via backfill | daily 02:00 UTC | — |

**Version scheme note:** CDC `_version = __lsn` (a 64-bit WAL position, monotonically increasing, roughly `(timeline<<32) | logid`). Backfill rows from batch use `_version = 0` so any CDC row (LSN > 0) always wins; rows that exist only via backfill have no newer version and stay. After a full backfill, CDC starts from the snapshot LSN and re-covers subsequent changes.

**Dim ETL details:** each batch inserts one `ReplacingMergeTree` block per chunk of 5,000 rows with `_version = toUnixTimestamp64Milli(updated_at)`; soft-delete is carried as `is_deleted = deleted_at IS NOT NULL`. Watermark is advanced in the same Postgres transaction that reads the chunk (or immediately after the ClickHouse insert succeeds — at-least-once; re-reading a chunk is idempotent due to `_version`). Watermark writes: `INSERT INTO etl_watermarks ... ON CONFLICT (pipeline) DO UPDATE`.

**Backfill procedure (any fact table):**

```bash
goisan ingest:backfill --table=orders --from=2025-01-01 --to=2025-06-30 --chunk=month
# 1. ensure the ClickHouse partition exists (created by DDL/TTL range)
# 2. per month: SELECT ... FROM orders WHERE placed_at >= m AND placed_at < m+1 ORDER BY placed_at, id
#    streamed in 50k-row batches → clickhouse-go `PrepareBatch` insert with _version=0
# 3. verify: reconcile_daily for each month (count + sum(total_minor))
# 4. CDC catches up in parallel; LSN versions win over _version=0 rows.
```

## 3.4 Freshness SLA & monitoring

| Table / view | SLA (p95) | Mechanism | Metric / alert |
|---|---|---|---|
| `analytics.orders`, `order_items`, `transactions` | **≤ 5 s** | CDC | `myco_cdc_lag_seconds` = `now() − Debezium event ts` (from `__lsn` vs `pg_current_wal_lsn()` lag API); alert > 30 s for 2 min |
| `analytics.order_events` | **≤ 10 s** | CDC | same metric with `table="order_events"` |
| `dim_customers`, `dim_products`, `dim_organizations` | **≤ 5 min** | batch every 60 s | `myco_etl_watermark_lag_seconds{pipeline}` = `now() − last_value`; alert > 10 min |
| `mv_*` rollups | **≤ 5 s** (insert-time) | chained MVs | `myco_clickhouse_ingest_delay_seconds` = `now() − max(created_at)` per fact table, alert > 30 s |
| `reconcile_daily` | daily 02:00 UTC | batch | `myco_reconcile_mismatch_total`; any mismatch pages |

How lag is measured (no guesswork):

1. **CDC lag (WAL → Kafka):** Kafka Connect JMX `debezium.postgresql.metrics.MilliSecondsBehindSource` scraped by `kafka-connect-prometheus-exporter` → Prometheus via `deploy/prometheus/prometheus.yml`.
2. **Kafka → ClickHouse lag:** ClickHouse `SELECT now() - max(created_at) FROM analytics.<fact> FINAL WHERE created_at > now() - INTERVAL 1 HOUR` executed by the `/readyz` probe and by a 15 s background gauge (`internal/ingest/lag.go`), exposed as `myco_clickhouse_ingest_delay_seconds{table}`.
3. **WAL retention:** `pg_replication_slots.pg_wal_lsn_diff(pg_current_wal_lsn(), confirmed_flush_lsn)` → `myco_cdc_wal_lag_bytes`, capacity alert at 1 GB.
4. **DLQ:** `SELECT count() FROM analytics.ingest_dlq WHERE received_at > now() - INTERVAL 5 MINUTE` → `myco_ingest_dlq_rows_total{source}`; alert on any increase > 10/min.

`/readyz` reports `503` if the analytics store is unreachable or a fact table's ingest delay exceeds its SLA × 6 (dashboard would be stale). `/healthz` checks process liveness only.

## 3.5 Failure handling

| Failure | Handling |
|---|---|
| Debezium deserialization / connector error | `errors.tolerance=all` + DLQ topic `cdc.dlq` with context headers; `errors.log.enable=true`; alert on DLQ rate; fix and replay from DLQ with `kafka-consumer-groups --reset-offsets` or a one-off replay job |
| ClickHouse row parse error (schema drift, bad timestamp) | `kafka_handle_error_mode='stream'`; `mv_dlq_*` writes `{source, error, raw}` to `analytics.ingest_dlq` (30-day TTL). Row is skipped; pipeline continues. Inspect → fix root cause → replay from Kafka by resetting the consumer group offset to the failed offset (offsets stored in Kafka `__consumer_offsets` under group `ch_analytics_<table>`) |
| Postgres → ClickHouse gap after outage | WAL retention (slot) guarantees replay from last committed LSN as long as WAL is not discarded; if slot invalidated (`wal_status=lost`), run `goisan ingest:backfill --table=... --from=... --to=...` + resnapshot connector |
| Batch ETL failure | Job retries (queue retry, 3 attempts, exponential backoff 10s/60s/300s); watermark only advances after successful insert; poison record goes to `failed_jobs` |
| Schema drift (new column / type change) | Policy: **additive only** in Postgres (new nullable column or column with default → ignored by ClickHouse `input_format_skip_unknown_fields=1`; add to DDL + staging table in the next CH migration). **Breaking changes** require: new column in CH with default → dual-write via new MV → cut over → drop old column. Debezium `table.include.list` + publication must be updated for new tables; connector pause/resume is a deploy step |
| Duplicate delivery (connector restart) | Deduped by `ReplacingMergeTree(_version)`; MVs over immutable facts see duplicate *inserts* — this is why `insert_deduplicate=1` and identical replayed blocks are dropped by ClickHouse block checksum; cross-block duplicates handled by `FINAL` reads (status is never in an MV) |
| Partition missing in Postgres | Insert fails loudly (`no partition of relation found for row`) → scheduler `ensure_monthly_partitions(..., 0, 3)` runs daily 00:05 UTC; alert on failed orders |

## 3.6 Idempotency & ordering guarantees per table

| Table | Write semantics | Dedup key | Ordering | Correctness caveat |
|---|---|---|---|---|
| `analytics.orders` | ReplacingMergeTree | `(organization_id, placed_at, order_id)`, version `__lsn` | per order id | `FINAL` required when reading current state |
| `analytics.order_items` | ReplacingMergeTree | `(organization_id, created_at, product_id, order_id, order_item_id)` | per line id | immutable in practice; MV exact |
| `analytics.transactions` | ReplacingMergeTree | `(organization_id, occurred_at, transaction_id)` | per tx id | append-only ledger; MV exact |
| `analytics.order_events` | ReplacingMergeTree | `(organization_id, occurred_at, event_id)` | per event id | append-only; MV exact |
| `analytics.dim_*` | ReplacingMergeTree | PK + `_version = updated_at ms` | per row id | batch single writer; no CDC consumer for dims |
| `mv_daily_revenue`, `mv_customer_lifetime` | AggregatingMergeTree | — | — | built from append-only `transactions`; duplicates blocked by Kafka block dedup |
| `mv_product_sales_daily` | AggregatingMergeTree | — | — | counts booked lines; cancelled orders reconciled nightly (`reconcile_daily` rebuilds last 3 days) |
| `mv_order_events_daily` | AggregatingMergeTree | — | — | built from append-only events |

**Transaction boundaries:** Postgres is the source of truth. ClickHouse may lag; it never drives a write decision. No read-modify-write crosses stores.

## 3.7 Metrics exposed by the app (`/metrics`)

| Metric | Type | Labels | Source |
|---|---|---|---|
| `myco_cdc_lag_seconds` | gauge | `table` | Debezium JMX exporter (federated/scraped) |
| `myco_cdc_wal_lag_bytes` | gauge | — | Postgres `pg_replication_slots` (poll 15 s) |
| `myco_clickhouse_ingest_delay_seconds` | gauge | `table` | `max(created_at)` per fact table (poll 15 s) |
| `myco_etl_watermark_lag_seconds` | gauge | `pipeline` | `now() − etl_watermarks.last_value` |
| `myco_ingest_dlq_rows_total` | counter | `source` | `system.query_log` / `ingest_dlq` delta |
| `myco_analytics_query_duration_seconds` | histogram | `query` (Q1..Q11), `status` | `internal/analytics/clickhouse` |
| `myco_oltp_query_duration_seconds` | histogram | `op` (select/insert/update/delete) | `internal/orm` |
| `myco_http_request_duration_seconds` | histogram | `route`, `method`, `status` | `internal/framework/middleware` |
| `myco_queue_jobs_total` | counter | `queue`, `job`, `result` | `internal/framework/queue` |
| `myco_reconcile_mismatch_total` | counter | `table` | `internal/ingest` |

**Alert thresholds:** CDC lag > 30 s (2 min) warn, > 5 min page; WAL lag > 1 GB page; CH ingest delay > 30 s warn, > 5 min page; watermark lag > 10 min warn; DLQ rate > 10/min warn, > 100/min page; reconcile mismatch ≥ 1 page. Grafana dashboard spec: `deploy/grafana/dashboard-ingest.json` (rows: Freshness, Pipeline health, Throughput, DLQ, ETL watermarks).

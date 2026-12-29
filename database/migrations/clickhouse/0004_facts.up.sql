-- Append-only event facts, fed from the transactional outbox (bond/payment/commission) and CDC (audit).
-- Each natural key (ORDER BY) is unique by the Postgres state machine (a bond is issued once, paid once ...),
-- so a replayed duplicate collapses on merge. Incremental MVs fire on INSERT, so their correctness
-- depends on exactly-once ingestion (Section 3) + nightly reconciliation R1.
-- Buckets: all dates/hours in Asia/Riyadh (platform reporting timezone); timestamps stored in UTC.

CREATE TABLE altamkeen.fact_bond_events
(
    association_id  UInt64,
    event_date      Date DEFAULT toDate(event_at, 'Asia/Riyadh') CODEC(Delta, ZSTD(1)),
    event_type      Enum8('issued' = 1, 'paid' = 2, 'cancelled' = 3, 'refunded' = 4),
    bond_id         UInt64                    CODEC(Delta, ZSTD(1)),
    event_at        DateTime64(3, 'UTC')      CODEC(Delta, ZSTD(1)),
    issued_at       DateTime64(3, 'UTC')      CODEC(Delta, ZSTD(1)),
    donor_id        UInt64                    CODEC(ZSTD(1)),
    cause_id        UInt64                    CODEC(ZSTD(1)),          -- 0 = general or multi-line
    marketer_id     UInt64                    CODEC(ZSTD(1)),          -- 0 = none
    channel         LowCardinality(String),
    currency        LowCardinality(String),
    amount_minor    Int64                     CODEC(T64, ZSTD(1)),
    allocations     Array(Tuple(cause_id UInt64, amount_minor Int64)) CODEC(ZSTD(1)),
    event_id        UUID                      CODEC(ZSTD(1)),
    _ingested_at    DateTime64(3, 'UTC') DEFAULT now64(3) CODEC(Delta, ZSTD(1)),
    INDEX idx_donor  donor_id     TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_amount amount_minor TYPE minmax             GRANULARITY 4
)
ENGINE = ReplacingMergeTree(_ingested_at)
PARTITION BY toYYYYMM(event_date)
ORDER BY (association_id, event_date, event_type, bond_id)
TTL event_date + INTERVAL 10 YEAR DELETE
SETTINGS index_granularity = 8192, non_replicated_deduplication_window = 10000;

CREATE TABLE altamkeen.fact_payment_outcomes
(
    association_id  UInt64,
    event_date      Date DEFAULT toDate(event_at, 'Asia/Riyadh') CODEC(Delta, ZSTD(1)),
    kind            Enum8('charge' = 1, 'refund' = 2),
    payment_id      UInt64                    CODEC(Delta, ZSTD(1)),
    event_at        DateTime64(3, 'UTC')      CODEC(Delta, ZSTD(1)),
    bond_id         UInt64                    CODEC(ZSTD(1)),
    method          LowCardinality(String),
    provider        LowCardinality(String),
    status          Enum8('succeeded' = 1, 'failed' = 2, 'voided' = 3),   -- terminal outcomes only
    failure_code    LowCardinality(String),
    currency        LowCardinality(String),
    amount_minor    Int64                     CODEC(T64, ZSTD(1)),
    event_id        UUID                      CODEC(ZSTD(1)),
    _ingested_at    DateTime64(3, 'UTC') DEFAULT now64(3) CODEC(Delta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(_ingested_at)
PARTITION BY toYYYYMM(event_date)
ORDER BY (association_id, event_date, kind, payment_id)
TTL event_date + INTERVAL 10 YEAR DELETE
SETTINGS non_replicated_deduplication_window = 10000;

CREATE TABLE altamkeen.fact_commission_events
(
    association_id     UInt64,
    event_date         Date DEFAULT toDate(event_at, 'Asia/Riyadh') CODEC(Delta, ZSTD(1)),
    event_type         Enum8('accrued' = 1, 'settled' = 2, 'cancelled' = 3),
    commission_id      UInt64                 CODEC(Delta, ZSTD(1)),
    event_at           DateTime64(3, 'UTC')   CODEC(Delta, ZSTD(1)),
    marketer_id        UInt64                 CODEC(ZSTD(1)),
    bond_id            UInt64                 CODEC(ZSTD(1)),
    plan_id            UInt64                 CODEC(ZSTD(1)),
    rate_bps           UInt16                 CODEC(T64, ZSTD(1)),
    base_amount_minor  Int64                  CODEC(T64, ZSTD(1)),
    amount_minor       Int64                  CODEC(T64, ZSTD(1)),
    currency           LowCardinality(String),
    event_id           UUID                   CODEC(ZSTD(1)),
    _ingested_at       DateTime64(3, 'UTC') DEFAULT now64(3) CODEC(Delta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(_ingested_at)
PARTITION BY toYYYYMM(event_date)
ORDER BY (association_id, event_date, event_type, commission_id)
TTL event_date + INTERVAL 10 YEAR DELETE
SETTINGS non_replicated_deduplication_window = 10000;

-- Section 3 revision: ip, user_agent and changes are NOT replicated (PDPL). Full detail stays in
-- Postgres (24 months) and the Parquet archive.
CREATE TABLE altamkeen.fact_audit
(
    effective_association_id     UInt64 DEFAULT if(on_behalf_of_association_id != 0, on_behalf_of_association_id, association_id),
    created_date                 Date   DEFAULT toDate(created_at, 'Asia/Riyadh') CODEC(Delta, ZSTD(1)),
    action                       LowCardinality(String),
    id                           UInt64           CODEC(Delta, ZSTD(1)),
    created_at                   DateTime64(3, 'UTC') CODEC(Delta, ZSTD(1)),
    association_id               UInt64,          -- 0 = platform-level action
    on_behalf_of_association_id  UInt64,
    actor_scope                  Enum8('platform' = 1, 'association' = 2, 'system' = 3),
    actor_user_id                UInt64           CODEC(ZSTD(1)),
    subject_type                 LowCardinality(String),
    subject_id                   UInt64           CODEC(ZSTD(1)),
    request_id                   String           CODEC(ZSTD(1)),
    _version                     UInt64
)
ENGINE = ReplacingMergeTree(_version)
PARTITION BY toYYYYMM(created_date)
ORDER BY (effective_association_id, created_date, action, id)
TTL created_date + INTERVAL 10 YEAR DELETE
SETTINGS non_replicated_deduplication_window = 10000;

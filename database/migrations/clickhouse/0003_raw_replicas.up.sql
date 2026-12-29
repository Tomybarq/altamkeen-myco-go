-- Raw CDC state replicas of financial tables. Used for reconciliation (R1), ad-hoc audits and backfills,
-- never for dashboards (they need FINAL). PARTITION BY uses an IMMUTABLE column only, so every version
-- of a row lands in the same partition and ReplacingMergeTree can collapse it.

CREATE TABLE altamkeen.raw_donation_bonds
(
    association_id  UInt64,
    id              UInt64                   CODEC(Delta, ZSTD(1)),
    donor_id        UInt64                   CODEC(ZSTD(1)),
    cause_id        UInt64                   CODEC(ZSTD(1)),     -- 0 = NULL
    marketer_id     UInt64                   CODEC(ZSTD(1)),     -- 0 = NULL
    bond_number     String                   CODEC(ZSTD(1)),
    channel         LowCardinality(String),
    amount_minor    Int64                    CODEC(T64, ZSTD(1)),
    currency        LowCardinality(String),
    status          Enum8('issued' = 1, 'paid' = 2, 'cancelled' = 3, 'refunded' = 4),
    issued_at       DateTime64(3, 'UTC')     CODEC(DoubleDelta, ZSTD(1)),
    paid_at         Nullable(DateTime64(3, 'UTC')),
    cancelled_at    Nullable(DateTime64(3, 'UTC')),
    refunded_at     Nullable(DateTime64(3, 'UTC')),
    _version        UInt64,
    _is_deleted     UInt8,
    _synced_at      DateTime64(3, 'UTC') DEFAULT now64(3) CODEC(Delta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
PARTITION BY toYYYYMM(issued_at)
ORDER BY (association_id, id)
TTL toDateTime(issued_at) + INTERVAL 10 YEAR DELETE;

CREATE TABLE altamkeen.raw_payments
(
    association_id     UInt64,
    id                 UInt64                CODEC(Delta, ZSTD(1)),
    bond_id            UInt64                CODEC(ZSTD(1)),
    kind               Enum8('charge' = 1, 'refund' = 2),
    parent_payment_id  UInt64                CODEC(ZSTD(1)),
    method             LowCardinality(String),
    provider           LowCardinality(String),
    status             LowCardinality(String),
    amount_minor       Int64                 CODEC(T64, ZSTD(1)),
    currency           LowCardinality(String),
    failure_code       LowCardinality(String),
    created_at         DateTime64(3, 'UTC')  CODEC(DoubleDelta, ZSTD(1)),
    updated_at         DateTime64(3, 'UTC')  CODEC(Delta, ZSTD(1)),
    _version           UInt64,
    _is_deleted        UInt8,
    _synced_at         DateTime64(3, 'UTC') DEFAULT now64(3) CODEC(Delta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
PARTITION BY toYYYYMM(created_at)
ORDER BY (association_id, id)
TTL toDateTime(created_at) + INTERVAL 10 YEAR DELETE;

CREATE TABLE altamkeen.raw_commission_entries
(
    association_id     UInt64,
    id                 UInt64                CODEC(Delta, ZSTD(1)),
    marketer_id        UInt64                CODEC(ZSTD(1)),
    bond_id            UInt64                CODEC(ZSTD(1)),
    plan_id            UInt64                CODEC(ZSTD(1)),
    rate_bps           UInt16                CODEC(T64, ZSTD(1)),
    base_amount_minor  Int64                 CODEC(T64, ZSTD(1)),
    amount_minor       Int64                 CODEC(T64, ZSTD(1)),
    currency           LowCardinality(String),
    status             Enum8('accrued' = 1, 'settled' = 2, 'cancelled' = 3),
    accrued_at         DateTime64(3, 'UTC')  CODEC(DoubleDelta, ZSTD(1)),
    settled_at         Nullable(DateTime64(3, 'UTC')),
    cancelled_at       Nullable(DateTime64(3, 'UTC')),
    _version           UInt64,
    _is_deleted        UInt8,
    _synced_at         DateTime64(3, 'UTC') DEFAULT now64(3) CODEC(Delta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
PARTITION BY toYYYYMM(accrued_at)
ORDER BY (association_id, id)
TTL toDateTime(accrued_at) + INTERVAL 10 YEAR DELETE;

CREATE TABLE altamkeen.raw_refunds
(
    association_id   UInt64,
    id               UInt64,
    bond_id          UInt64,
    reason_code      LowCardinality(String),
    amount_minor     Int64                  CODEC(T64, ZSTD(1)),
    currency         LowCardinality(String),
    status           LowCardinality(String),
    requested_at     DateTime64(3, 'UTC')   CODEC(Delta, ZSTD(1)),
    processed_at     Nullable(DateTime64(3, 'UTC')),
    _version         UInt64,
    _is_deleted      UInt8
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
ORDER BY (association_id, id);

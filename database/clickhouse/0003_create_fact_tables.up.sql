-- ClickHouse 0003 — facts for the donations domain, fed by CDC (Kafka engine, see 0005)
-- and by the batch backfill (`goisan ingest backfill`).
--
-- Every fact is ReplacingMergeTree(_version, is_deleted): at-least-once CDC delivery
-- and Postgres updates are deduplicated by _version = Postgres LSN (or
-- updated_at epoch millis for rows seeded by the batch loader). Mutable facts
-- (bond status, payment status, refund workflow, commission status) are queried
-- with FINAL; purely append-only facts (bond_items, domain_events, audit_logs)
-- may be read without FINAL and back aggregating MVs (0004).
--
-- Financial facts keep 120 months in ClickHouse (the OLTP hot window is 60
-- months; older partitions are archived to Parquet and also land here).

CREATE TABLE IF NOT EXISTS analytics.donation_bonds
(
    association_id UInt64,
    bond_id        UInt64,
    public_id      UUID,
    bond_number    String CODEC(ZSTD(1)),
    donor_id       UInt64,
    cause_id       UInt64,                       -- 0 = no single cause (general bond or multi-line via bond_items)
    marketer_id    UInt64,                       -- 0 = no marketer attributed
    channel        LowCardinality(String),
    amount_minor   Int64 CODEC(Delta(8), ZSTD(1)),
    currency       LowCardinality(FixedString(3)),
    status         LowCardinality(String),       -- issued | paid | cancelled | refunded
    issued_at      DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    paid_at        DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    cancelled_at   DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    refunded_at    DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    created_at     DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at     DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted     UInt8,
    _version       UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(issued_at)
ORDER BY (association_id, issued_at, bond_id)
TTL issued_at + INTERVAL 120 MONTH;

CREATE TABLE IF NOT EXISTS analytics.bond_items
(
    association_id UInt64,
    bond_item_id   UInt64,
    bond_id        UInt64,
    cause_id       UInt64,
    line_no        UInt16,
    description    String CODEC(ZSTD(1)),
    amount_minor   Int64 CODEC(Delta(8), ZSTD(1)),
    created_at     DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted     UInt8,
    _version       UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(created_at)
ORDER BY (association_id, created_at, cause_id, bond_id, line_no, bond_item_id)
TTL created_at + INTERVAL 120 MONTH;

CREATE TABLE IF NOT EXISTS analytics.payments
(
    association_id     UInt64,
    payment_id         UInt64,
    public_id          UUID,
    bond_id            UInt64,
    kind               LowCardinality(String),   -- charge | refund
    parent_payment_id  UInt64,                   -- refund -> original charge, else 0
    method             LowCardinality(String),
    provider           LowCardinality(String),
    provider_ref       String CODEC(ZSTD(1)),
    status             LowCardinality(String),   -- initiated | authorized | captured | succeeded | failed | voided
    amount_minor       Int64 CODEC(Delta(8), ZSTD(1)),
    currency           LowCardinality(FixedString(3)),
    failure_code       String CODEC(ZSTD(1)),
    created_at         DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at         DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted         UInt8,
    _version           UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(created_at)
ORDER BY (association_id, created_at, payment_id)
TTL created_at + INTERVAL 120 MONTH;

CREATE TABLE IF NOT EXISTS analytics.refunds
(
    association_id     UInt64,
    refund_id          UInt64,
    public_id          UUID,
    bond_id            UInt64,
    requested_by_user_id UInt64,
    approved_by_user_id  UInt64,                 -- 0 = not yet approved
    reason_code        LowCardinality(String),
    amount_minor       Int64 CODEC(Delta(8), ZSTD(1)),
    currency           LowCardinality(FixedString(3)),
    status             LowCardinality(String),   -- requested | approved | rejected | processed
    requested_at       DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    decided_at         DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    processed_at       DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    created_at         DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at         DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted         UInt8,
    _version           UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(requested_at)
ORDER BY (association_id, requested_at, refund_id)
TTL requested_at + INTERVAL 120 MONTH;

CREATE TABLE IF NOT EXISTS analytics.commission_entries
(
    association_id      UInt64,
    commission_entry_id UInt64,
    public_id           UUID,
    marketer_id         UInt64,
    bond_id             UInt64,
    plan_id             UInt64,                  -- 0 = rate override without plan
    rate_bps            UInt16,
    base_amount_minor   Int64 CODEC(Delta(8), ZSTD(1)),
    amount_minor        Int64 CODEC(Delta(8), ZSTD(1)),
    currency            LowCardinality(FixedString(3)),
    status              LowCardinality(String),  -- accrued | settled | cancelled
    accrued_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    settled_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    cancelled_at        DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    created_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted          UInt8,
    _version            UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(accrued_at)
ORDER BY (association_id, accrued_at, marketer_id, commission_entry_id)
TTL accrued_at + INTERVAL 120 MONTH;

-- Domain events replicated from the OLTP transactional outbox (append-only).
-- outbox_events is pruned after 7 days in Postgres; ClickHouse is the long-term log.
CREATE TABLE IF NOT EXISTS analytics.domain_events
(
    association_id UInt64,
    event_id       UUID,
    aggregate_type LowCardinality(String),
    aggregate_id   UInt64,
    event_type     LowCardinality(String),
    payload        String CODEC(ZSTD(3)),
    occurred_at    DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted     UInt8,
    _version       UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(occurred_at)
ORDER BY (association_id, occurred_at, event_id)
TTL occurred_at + INTERVAL 36 MONTH;

-- Audit trail replicated from OLTP audit_logs (append-only).
-- association_id = 0 encodes a platform-level action; operator actions inside an
-- association carry on_behalf_of_association_id.
CREATE TABLE IF NOT EXISTS analytics.audit_logs
(
    association_id              UInt64,
    audit_id                    UInt64,
    actor_user_id               UInt64,
    actor_scope                 LowCardinality(String),  -- platform | association | system
    on_behalf_of_association_id UInt64,
    action                      LowCardinality(String),
    subject_type                LowCardinality(String),
    subject_id                  UInt64,
    request_id                  String CODEC(ZSTD(1)),
    ip                          String CODEC(ZSTD(1)),
    user_agent                  String CODEC(ZSTD(3)),
    changes                     String CODEC(ZSTD(3)),
    created_at                  DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted                  UInt8,
    _version                    UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
PARTITION BY toYYYYMM(created_at)
ORDER BY (association_id, created_at, audit_id)
TTL created_at + INTERVAL 60 MONTH;

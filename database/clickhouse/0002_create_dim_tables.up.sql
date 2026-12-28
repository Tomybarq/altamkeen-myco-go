-- ClickHouse 0002 — dimensions for the donations domain.
-- Fed by the batch dimension sync (`goisan ingest dims`, see docs/03-ingest-pipeline.md),
-- never by request-path writes. ReplacingMergeTree(_version, is_deleted) deduplicates
-- re-syncs: _version = greatest(updated_at epoch millis, LSN) from the OLTP row.
-- Dimensions hold no contact PII (no phone/email values): donor_contacts stays in Postgres.

CREATE TABLE IF NOT EXISTS analytics.dim_associations
(
    association_id   UInt64,
    code             LowCardinality(String),
    slug             String CODEC(ZSTD(1)),
    name_ar          String CODEC(ZSTD(1)),
    name_en          String CODEC(ZSTD(1)),
    default_currency LowCardinality(FixedString(3)),
    locale           LowCardinality(String),
    timezone         LowCardinality(String),
    status           LowCardinality(String),
    created_at       DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at       DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted       UInt8,
    _version         UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
ORDER BY association_id;

CREATE TABLE IF NOT EXISTS analytics.dim_donors
(
    association_id      UInt64,
    donor_id            UInt64,
    donor_type          LowCardinality(String),
    country             LowCardinality(String),
    city                String CODEC(ZSTD(1)),
    is_anonymous        UInt8,
    kyc_level           LowCardinality(String),
    acquisition_channel LowCardinality(String),
    erased              UInt8,
    created_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted          UInt8,
    _version            UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
ORDER BY (association_id, donor_id);

CREATE TABLE IF NOT EXISTS analytics.dim_causes
(
    association_id      UInt64,
    cause_id            UInt64,
    title_ar            String CODEC(ZSTD(1)),
    title_en            String CODEC(ZSTD(1)),
    category            LowCardinality(String),
    currency            LowCardinality(FixedString(3)),
    target_amount_minor Int64 CODEC(Delta(8), ZSTD(1)),
    has_target          UInt8,
    status              LowCardinality(String),
    starts_at           DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    ends_at             DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    created_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at          DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted          UInt8,
    _version            UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
ORDER BY (association_id, cause_id);

-- Marketers are either association-owned (association_id > 0) or platform-wide
-- (association_id = 0). Links to associations (marketer_associations) and
-- commission plans are reflected on the commission_entries fact instead of a
-- bridge dimension: one effective rate per accrual is snapshotted in OLTP.
CREATE TABLE IF NOT EXISTS analytics.dim_marketers
(
    marketer_id    UInt64,
    association_id UInt64,
    full_name      String CODEC(ZSTD(1)),
    phone          String CODEC(ZSTD(1)),
    email          String CODEC(ZSTD(1)),
    status         LowCardinality(String),
    created_at     DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    updated_at     DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    is_deleted     UInt8,
    _version       UInt64 CODEC(Delta(8), ZSTD(1))
)
ENGINE = ReplacingMergeTree(_version, is_deleted)
ORDER BY marketer_id;

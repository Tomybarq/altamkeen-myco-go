-- Dimensions: CDC replicas of slow-changing tables. NO personal data (PDPL): no names, emails or phones.
-- _version = Postgres LSN of the change; _is_deleted = 1 for soft/hard deletes.

CREATE TABLE altamkeen.dim_association
(
    association_id    UInt64,
    code              LowCardinality(String),
    name_ar           String                  CODEC(ZSTD(1)),
    default_currency  LowCardinality(String),
    timezone          LowCardinality(String),
    status            LowCardinality(String),
    created_at        DateTime64(3, 'UTC')    CODEC(Delta, ZSTD(1)),
    _version          UInt64,
    _is_deleted       UInt8
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
ORDER BY association_id;

CREATE TABLE altamkeen.dim_cause
(
    association_id       UInt64,
    cause_id             UInt64                CODEC(Delta, ZSTD(1)),
    title_ar             String                CODEC(ZSTD(3)),
    title_en             String                CODEC(ZSTD(3)),
    category             LowCardinality(String),
    target_amount_minor  Int64                 CODEC(T64, ZSTD(1)),   -- 0 = open-ended
    currency             LowCardinality(String),
    status               LowCardinality(String),
    starts_at            DateTime64(3, 'UTC')  CODEC(Delta, ZSTD(1)),
    ends_at              DateTime64(3, 'UTC')  CODEC(Delta, ZSTD(1)),
    _version             UInt64,
    _is_deleted          UInt8
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
ORDER BY (association_id, cause_id);

CREATE TABLE altamkeen.dim_marketer
(
    marketer_id               UInt64,
    home_association_id       UInt64,          -- 0 = platform marketer
    status                    LowCardinality(String),
    created_at                DateTime64(3, 'UTC') CODEC(Delta, ZSTD(1)),
    _version                  UInt64,
    _is_deleted               UInt8
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
ORDER BY marketer_id;

CREATE TABLE altamkeen.dim_donor
(
    association_id       UInt64,
    donor_id             UInt64                 CODEC(Delta, ZSTD(1)),
    donor_type           LowCardinality(String),
    country              LowCardinality(String),
    city                 LowCardinality(String),
    kyc_level            LowCardinality(String),
    acquisition_channel  LowCardinality(String),
    is_anonymous         UInt8,
    is_erased            UInt8,                 -- PDPL pseudonymised in Postgres
    created_at           DateTime64(3, 'UTC')   CODEC(Delta, ZSTD(1)),
    _version             UInt64,
    _is_deleted          UInt8
)
ENGINE = ReplacingMergeTree(_version, _is_deleted)
ORDER BY (association_id, donor_id);

-- FX: loaded by the daily batch ETL (Section 3). Money is never Float: Decimal only.
-- sar_factor converts one minor unit of `currency` into SAR minor units (already adjusted for decimal_places).
CREATE TABLE altamkeen.fx_rates
(
    currency        LowCardinality(String),
    valid_from      Date,
    valid_to        Date,
    rate_to_sar     Decimal(18, 9),
    decimal_places  UInt8,
    sar_factor      Decimal(18, 9),
    source          LowCardinality(String),
    _version        UInt64
)
ENGINE = ReplacingMergeTree(_version)
ORDER BY (currency, valid_from);

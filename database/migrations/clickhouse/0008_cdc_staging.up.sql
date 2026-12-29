-- 0008: landing tables for Debezium CDC state topics (Kafka Connect ClickHouse sink, at-least-once)
-- and MVs that type-convert into dim_* / raw_*. Idempotent: target version = Postgres LSN.
-- Unknown fields are ignored (sink setting input_format_skip_unknown_fields=1) => additive PG changes never break ingest.
-- Source columns are always referenced as s.<col> to avoid alias cycles.

-- ---------- associations -> dim_association
CREATE TABLE altamkeen.stg_associations
(
    id UInt64, code String, name_ar String, default_currency String, timezone String, status String,
    created_at String, updated_at String, deleted_at Nullable(String),
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_associations TO altamkeen.dim_association AS
SELECT s.id AS association_id, s.code AS code, s.name_ar AS name_ar, s.default_currency AS default_currency,
       s.timezone AS timezone, s.status AS status,
       parseDateTime64BestEffort(s.created_at, 3, 'UTC') AS created_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true' OR s.deleted_at IS NOT NULL) AS _is_deleted
FROM altamkeen.stg_associations AS s;

-- ---------- donation_causes -> dim_cause
CREATE TABLE altamkeen.stg_donation_causes
(
    id UInt64, association_id UInt64, title_ar String, title_en Nullable(String), category String,
    target_amount_minor Nullable(Int64), currency String, status String,
    starts_at Nullable(String), ends_at Nullable(String), updated_at String, deleted_at Nullable(String),
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (association_id, id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_donation_causes TO altamkeen.dim_cause AS
SELECT s.association_id AS association_id, s.id AS cause_id, s.title_ar AS title_ar,
       ifNull(s.title_en, '') AS title_en, s.category AS category,
       ifNull(s.target_amount_minor, 0) AS target_amount_minor, s.currency AS currency, s.status AS status,
       ifNull(parseDateTime64BestEffortOrNull(s.starts_at, 3, 'UTC'), toDateTime64(0, 3, 'UTC')) AS starts_at,
       ifNull(parseDateTime64BestEffortOrNull(s.ends_at, 3, 'UTC'), toDateTime64(0, 3, 'UTC')) AS ends_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true' OR s.deleted_at IS NOT NULL) AS _is_deleted
FROM altamkeen.stg_donation_causes AS s;

-- ---------- marketers -> dim_marketer
CREATE TABLE altamkeen.stg_marketers
(
    id UInt64, association_id Nullable(UInt64), status String,
    created_at String, updated_at String, deleted_at Nullable(String),
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_marketers TO altamkeen.dim_marketer AS
SELECT s.id AS marketer_id, ifNull(s.association_id, 0) AS home_association_id, s.status AS status,
       parseDateTime64BestEffort(s.created_at, 3, 'UTC') AS created_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true' OR s.deleted_at IS NOT NULL) AS _is_deleted
FROM altamkeen.stg_marketers AS s;

-- ---------- donors -> dim_donor (no PII columns are published)
CREATE TABLE altamkeen.stg_donors
(
    id UInt64, association_id UInt64, donor_type String, country Nullable(String), city Nullable(String),
    is_anonymous Bool, kyc_level String, acquisition_channel String, erased_at Nullable(String),
    created_at String, updated_at String, deleted_at Nullable(String),
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (association_id, id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_donors TO altamkeen.dim_donor AS
SELECT s.association_id AS association_id, s.id AS donor_id, s.donor_type AS donor_type,
       ifNull(s.country, '') AS country, ifNull(s.city, '') AS city, s.kyc_level AS kyc_level,
       s.acquisition_channel AS acquisition_channel, toUInt8(s.is_anonymous) AS is_anonymous,
       toUInt8(s.erased_at IS NOT NULL) AS is_erased,
       parseDateTime64BestEffort(s.created_at, 3, 'UTC') AS created_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true' OR s.deleted_at IS NOT NULL) AS _is_deleted
FROM altamkeen.stg_donors AS s;

-- ---------- donation_bonds -> raw_donation_bonds
CREATE TABLE altamkeen.stg_donation_bonds
(
    id UInt64, association_id UInt64, donor_id UInt64, cause_id Nullable(UInt64), marketer_id Nullable(UInt64),
    bond_number String, channel String, amount_minor Int64, currency String, status String,
    issued_at String, paid_at Nullable(String), cancelled_at Nullable(String), refunded_at Nullable(String),
    updated_at String,
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (association_id, id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_donation_bonds TO altamkeen.raw_donation_bonds AS
SELECT s.association_id AS association_id, s.id AS id, s.donor_id AS donor_id,
       ifNull(s.cause_id, 0) AS cause_id, ifNull(s.marketer_id, 0) AS marketer_id,
       s.bond_number AS bond_number, s.channel AS channel, s.amount_minor AS amount_minor, s.currency AS currency,
       CAST(s.status AS Enum8('issued' = 1, 'paid' = 2, 'cancelled' = 3, 'refunded' = 4)) AS status,
       parseDateTime64BestEffort(s.issued_at, 3, 'UTC')          AS issued_at,
       parseDateTime64BestEffortOrNull(s.paid_at, 3, 'UTC')      AS paid_at,
       parseDateTime64BestEffortOrNull(s.cancelled_at, 3, 'UTC') AS cancelled_at,
       parseDateTime64BestEffortOrNull(s.refunded_at, 3, 'UTC')  AS refunded_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true') AS _is_deleted
FROM altamkeen.stg_donation_bonds AS s;

-- ---------- payments -> raw_payments
CREATE TABLE altamkeen.stg_payments
(
    id UInt64, created_at String, association_id UInt64, bond_id UInt64, kind String,
    parent_payment_id Nullable(UInt64), method String, provider String, status String,
    amount_minor Int64, currency String, failure_code Nullable(String), updated_at String,
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (association_id, id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_payments TO altamkeen.raw_payments AS
SELECT s.association_id AS association_id, s.id AS id, s.bond_id AS bond_id,
       CAST(s.kind AS Enum8('charge' = 1, 'refund' = 2)) AS kind,
       ifNull(s.parent_payment_id, 0) AS parent_payment_id,
       s.method AS method, s.provider AS provider, s.status AS status,
       s.amount_minor AS amount_minor, s.currency AS currency, ifNull(s.failure_code, '') AS failure_code,
       parseDateTime64BestEffort(s.created_at, 3, 'UTC') AS created_at,
       parseDateTime64BestEffort(s.updated_at, 3, 'UTC') AS updated_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true') AS _is_deleted
FROM altamkeen.stg_payments AS s;

-- ---------- commission_entries -> raw_commission_entries
CREATE TABLE altamkeen.stg_commission_entries
(
    id UInt64, association_id UInt64, marketer_id UInt64, bond_id UInt64, plan_id Nullable(UInt64),
    rate_bps UInt16, base_amount_minor Int64, amount_minor Int64, currency String, status String,
    accrued_at String, settled_at Nullable(String), cancelled_at Nullable(String), updated_at String,
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (association_id, id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_commission_entries TO altamkeen.raw_commission_entries AS
SELECT s.association_id AS association_id, s.id AS id, s.marketer_id AS marketer_id, s.bond_id AS bond_id,
       ifNull(s.plan_id, 0) AS plan_id, s.rate_bps AS rate_bps,
       s.base_amount_minor AS base_amount_minor, s.amount_minor AS amount_minor, s.currency AS currency,
       CAST(s.status AS Enum8('accrued' = 1, 'settled' = 2, 'cancelled' = 3)) AS status,
       parseDateTime64BestEffort(s.accrued_at, 3, 'UTC')          AS accrued_at,
       parseDateTime64BestEffortOrNull(s.settled_at, 3, 'UTC')    AS settled_at,
       parseDateTime64BestEffortOrNull(s.cancelled_at, 3, 'UTC')  AS cancelled_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true') AS _is_deleted
FROM altamkeen.stg_commission_entries AS s;

-- ---------- refunds -> raw_refunds
CREATE TABLE altamkeen.stg_refunds
(
    id UInt64, association_id UInt64, bond_id UInt64, reason_code String, amount_minor Int64, currency String,
    status String, requested_at String, processed_at Nullable(String), updated_at String,
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY (association_id, id, __lsn) TTL toDateTime(_received_at) + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_refunds TO altamkeen.raw_refunds AS
SELECT s.association_id AS association_id, s.id AS id, s.bond_id AS bond_id, s.reason_code AS reason_code,
       s.amount_minor AS amount_minor, s.currency AS currency, s.status AS status,
       parseDateTime64BestEffort(s.requested_at, 3, 'UTC')        AS requested_at,
       parseDateTime64BestEffortOrNull(s.processed_at, 3, 'UTC')  AS processed_at,
       s.__lsn AS _version,
       toUInt8(s.__deleted = 'true') AS _is_deleted
FROM altamkeen.stg_refunds AS s;

-- ---------- heartbeat -> end-to-end CDC freshness probe
CREATE TABLE altamkeen.stg_debezium_heartbeat
(
    id UInt16, ts String,
    __lsn UInt64, __deleted String DEFAULT 'false', __source_ts_ms UInt64,
    _received_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree ORDER BY _received_at TTL toDateTime(_received_at) + INTERVAL 1 DAY;

CREATE TABLE altamkeen.cdc_heartbeat
(
    source_ts    DateTime64(3, 'UTC'),
    received_at  DateTime64(3, 'UTC')
)
ENGINE = MergeTree ORDER BY received_at TTL toDateTime(received_at) + INTERVAL 2 DAY;

CREATE MATERIALIZED VIEW altamkeen.mv_stg_heartbeat TO altamkeen.cdc_heartbeat AS
SELECT parseDateTime64BestEffort(s.ts, 3, 'UTC') AS source_ts, s._received_at AS received_at
FROM altamkeen.stg_debezium_heartbeat AS s;

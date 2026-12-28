-- ClickHouse 0005 — CDC ingest for the donations domain.
-- Debezium (ExtractNewRecordState, delete.handling.mode=rewrite, add.fields=lsn)
-- emits one flat JSON object per row change on topics cdc.public.<table>:
--   timestamps  -> ISO-8601 strings (staged as String, parsed in the MV),
--   booleans    -> JSON booleans (staged as Bool, narrowed to UInt8),
--   nullable    -> JSON null (staged as Nullable(...)),
--   __deleted   -> "true"/"false" (soft/hard delete flag),
--   __lsn       -> Postgres WAL LSN, used as the ReplacingMergeTree version.
-- Malformed rows are routed to analytics.ingest_dlq via kafka_handle_error_mode='stream'.
--
-- Dimensions (associations/donors/causes/marketers) are ALSO backfilled by the
-- batch dimension sync (`goisan ingest dims`); CDC keeps them current.

CREATE TABLE IF NOT EXISTS analytics.ingest_dlq
(
    source      LowCardinality(String),
    error       String CODEC(ZSTD(1)),
    raw         String CODEC(ZSTD(1)),
    received_at DateTime DEFAULT now()
)
ENGINE = MergeTree
ORDER BY (source, received_at)
TTL received_at + INTERVAL 30 DAY;

-- ---------------------------------------------------------------------------
-- associations -> dim_associations
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_associations
(
    id               UInt64,
    public_id        UUID,
    code             String,
    slug             String,
    name_ar          String,
    name_en          Nullable(String),
    license_number   Nullable(String),
    default_currency String,
    locale           String,
    timezone         String,
    status           String,
    created_at       String,
    updated_at       String,
    deleted_at       Nullable(String),
    __deleted        String,
    __lsn            UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.associations',
         kafka_group_name = 'ch_analytics_associations',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_associations TO analytics.ingest_dlq AS
SELECT 'associations' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_associations WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_associations TO analytics.dim_associations AS
SELECT
    id AS association_id,
    code,
    slug,
    name_ar,
    coalesce(name_en, '') AS name_en,
    toFixedString(default_currency, 3) AS default_currency,
    locale,
    timezone,
    status,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true' OR deleted_at IS NOT NULL, 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_associations
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- donors -> dim_donors  (no contact PII crosses into ClickHouse)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_donors
(
    id                  UInt64,
    public_id           UUID,
    association_id      UInt64,
    donor_type          String,
    display_name        Nullable(String),
    organization_cr     Nullable(String),
    country             Nullable(String),
    city                Nullable(String),
    is_anonymous        Bool,
    kyc_level           String,
    kyc_verified_at     Nullable(String),
    acquisition_channel String,
    erased_at           Nullable(String),
    created_at          String,
    updated_at          String,
    deleted_at          Nullable(String),
    __deleted           String,
    __lsn               UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.donors',
         kafka_group_name = 'ch_analytics_donors',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_donors TO analytics.ingest_dlq AS
SELECT 'donors' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_donors WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_donors TO analytics.dim_donors AS
SELECT
    association_id,
    id AS donor_id,
    donor_type,
    coalesce(country, '') AS country,
    coalesce(city, '') AS city,
    toUInt8(is_anonymous) AS is_anonymous,
    kyc_level,
    acquisition_channel,
    if(erased_at IS NOT NULL, 1, 0) AS erased,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true' OR deleted_at IS NOT NULL, 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_donors
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- donation_causes -> dim_causes
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_donation_causes
(
    id                  UInt64,
    public_id           UUID,
    association_id      UInt64,
    title_ar            String,
    title_en            Nullable(String),
    description         Nullable(String),
    category            String,
    target_amount_minor Nullable(Int64),
    currency            String,
    status              String,
    starts_at           Nullable(String),
    ends_at             Nullable(String),
    created_at          String,
    updated_at          String,
    deleted_at          Nullable(String),
    __deleted           String,
    __lsn               UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.donation_causes',
         kafka_group_name = 'ch_analytics_donation_causes',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_donation_causes TO analytics.ingest_dlq AS
SELECT 'donation_causes' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_donation_causes WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_donation_causes TO analytics.dim_causes AS
SELECT
    association_id,
    id AS cause_id,
    title_ar,
    coalesce(title_en, '') AS title_en,
    category,
    toFixedString(currency, 3) AS currency,
    coalesce(target_amount_minor, toInt64(0)) AS target_amount_minor,
    if(target_amount_minor IS NULL, 0, 1) AS has_target,
    status,
    if(starts_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(starts_at), 3, 'UTC')) AS starts_at,
    if(ends_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(ends_at), 3, 'UTC')) AS ends_at,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true' OR deleted_at IS NOT NULL, 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_donation_causes
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- marketers -> dim_marketers  (association_id NULL => platform marketer => 0)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_marketers
(
    id             UInt64,
    public_id      UUID,
    association_id Nullable(UInt64),
    full_name      String,
    phone          Nullable(String),
    email          Nullable(String),
    status         String,
    created_at     String,
    updated_at     String,
    deleted_at     Nullable(String),
    __deleted      String,
    __lsn          UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.marketers',
         kafka_group_name = 'ch_analytics_marketers',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_marketers TO analytics.ingest_dlq AS
SELECT 'marketers' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_marketers WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_marketers TO analytics.dim_marketers AS
SELECT
    id AS marketer_id,
    coalesce(association_id, toUInt64(0)) AS association_id,
    full_name,
    coalesce(phone, '') AS phone,
    coalesce(email, '') AS email,
    status,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true' OR deleted_at IS NOT NULL, 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_marketers
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- donation_bonds -> donation_bonds  (immutable after issue; no hard delete)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_donation_bonds
(
    id             UInt64,
    public_id      UUID,
    association_id UInt64,
    donor_id       UInt64,
    cause_id       Nullable(UInt64),
    marketer_id    Nullable(UInt64),
    bond_number    String,
    channel        String,
    amount_minor   Int64,
    currency       String,
    status         String,
    issued_at      String,
    paid_at        Nullable(String),
    cancelled_at   Nullable(String),
    refunded_at    Nullable(String),
    version        UInt32,
    created_at     String,
    updated_at     String,
    __deleted      String,
    __lsn          UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.donation_bonds',
         kafka_group_name = 'ch_analytics_donation_bonds',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_donation_bonds TO analytics.ingest_dlq AS
SELECT 'donation_bonds' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_donation_bonds WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_donation_bonds TO analytics.donation_bonds AS
SELECT
    association_id,
    id AS bond_id,
    public_id,
    bond_number,
    donor_id,
    coalesce(cause_id, toUInt64(0)) AS cause_id,
    coalesce(marketer_id, toUInt64(0)) AS marketer_id,
    channel,
    amount_minor,
    toFixedString(currency, 3) AS currency,
    status,
    parseDateTime64BestEffort(issued_at, 3, 'UTC') AS issued_at,
    if(paid_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(paid_at), 3, 'UTC')) AS paid_at,
    if(cancelled_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(cancelled_at), 3, 'UTC')) AS cancelled_at,
    if(refunded_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(refunded_at), 3, 'UTC')) AS refunded_at,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true', 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_donation_bonds
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- bond_items -> bond_items  (append-only lines of a multi-line bond)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_bond_items
(
    id             UInt64,
    association_id UInt64,
    bond_id        UInt64,
    cause_id       UInt64,
    line_no        UInt16,
    description    Nullable(String),
    amount_minor   Int64,
    created_at     String,
    __deleted      String,
    __lsn          UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.bond_items',
         kafka_group_name = 'ch_analytics_bond_items',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_bond_items TO analytics.ingest_dlq AS
SELECT 'bond_items' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_bond_items WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_bond_items TO analytics.bond_items AS
SELECT
    association_id,
    id AS bond_item_id,
    bond_id,
    cause_id,
    line_no,
    coalesce(description, '') AS description,
    amount_minor,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    if(__deleted = 'true', 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_bond_items
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- payments -> payments  (partitioned in OLTP; monthly partitions here)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_payments
(
    id                 UInt64,
    public_id          UUID,
    association_id     UInt64,
    bond_id            UInt64,
    kind               String,
    parent_payment_id  Nullable(UInt64),
    parent_created_at  Nullable(String),
    method             String,
    provider           String,
    provider_ref       Nullable(String),
    status             String,
    amount_minor       Int64,
    currency           String,
    failure_code       Nullable(String),
    created_at         String,
    updated_at         String,
    __deleted          String,
    __lsn              UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.payments',
         kafka_group_name = 'ch_analytics_payments',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_payments TO analytics.ingest_dlq AS
SELECT 'payments' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_payments WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_payments TO analytics.payments AS
SELECT
    association_id,
    id AS payment_id,
    public_id,
    bond_id,
    kind,
    coalesce(parent_payment_id, toUInt64(0)) AS parent_payment_id,
    method,
    provider,
    coalesce(provider_ref, '') AS provider_ref,
    status,
    amount_minor,
    toFixedString(currency, 3) AS currency,
    coalesce(failure_code, '') AS failure_code,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true', 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_payments
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- refunds -> refunds
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_refunds
(
    id                         UInt64,
    public_id                  UUID,
    association_id             UInt64,
    bond_id                    UInt64,
    requested_by_user_id       UInt64,
    approved_by_user_id        Nullable(UInt64),
    reason_code                String,
    reason_note                Nullable(String),
    amount_minor               Int64,
    currency                   String,
    status                     String,
    refund_payment_id          Nullable(UInt64),
    refund_payment_created_at  Nullable(String),
    requested_at               String,
    decided_at                 Nullable(String),
    processed_at               Nullable(String),
    created_at                 String,
    updated_at                 String,
    __deleted                  String,
    __lsn                      UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.refunds',
         kafka_group_name = 'ch_analytics_refunds',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_refunds TO analytics.ingest_dlq AS
SELECT 'refunds' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_refunds WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_refunds TO analytics.refunds AS
SELECT
    association_id,
    id AS refund_id,
    public_id,
    bond_id,
    requested_by_user_id,
    coalesce(approved_by_user_id, toUInt64(0)) AS approved_by_user_id,
    reason_code,
    amount_minor,
    toFixedString(currency, 3) AS currency,
    status,
    parseDateTime64BestEffort(requested_at, 3, 'UTC') AS requested_at,
    if(decided_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(decided_at), 3, 'UTC')) AS decided_at,
    if(processed_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(processed_at), 3, 'UTC')) AS processed_at,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true', 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_refunds
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- commission_entries -> commission_entries
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_commission_entries
(
    id                 UInt64,
    public_id          UUID,
    association_id     UInt64,
    marketer_id        UInt64,
    bond_id            UInt64,
    plan_id            Nullable(UInt64),
    rate_bps           UInt16,
    base_amount_minor  Int64,
    amount_minor       Int64,
    currency           String,
    status             String,
    accrued_at         String,
    settled_at         Nullable(String),
    cancelled_at       Nullable(String),
    settlement_ref     Nullable(String),
    created_at         String,
    updated_at         String,
    __deleted          String,
    __lsn              UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.commission_entries',
         kafka_group_name = 'ch_analytics_commission_entries',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_commission_entries TO analytics.ingest_dlq AS
SELECT 'commission_entries' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_commission_entries WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_commission_entries TO analytics.commission_entries AS
SELECT
    association_id,
    id AS commission_entry_id,
    public_id,
    marketer_id,
    bond_id,
    coalesce(plan_id, toUInt64(0)) AS plan_id,
    rate_bps,
    base_amount_minor,
    amount_minor,
    toFixedString(currency, 3) AS currency,
    status,
    parseDateTime64BestEffort(accrued_at, 3, 'UTC') AS accrued_at,
    if(settled_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(settled_at), 3, 'UTC')) AS settled_at,
    if(cancelled_at IS NULL, toDateTime64(0, 3, 'UTC'),
       parseDateTime64BestEffort(assumeNotNull(cancelled_at), 3, 'UTC')) AS cancelled_at,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    parseDateTime64BestEffort(updated_at, 3, 'UTC') AS updated_at,
    if(__deleted = 'true', 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_commission_entries
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- outbox_events -> domain_events  (append-only; pruned after 7d in OLTP,
-- kept long-term in ClickHouse as the analytics event log)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_outbox_events
(
    id             UInt64,
    event_id       UUID,
    association_id UInt64,
    aggregate_type String,
    aggregate_id   UInt64,
    event_type     String,
    payload        Nullable(String),
    occurred_at    String,
    __deleted      String,
    __lsn          UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.outbox_events',
         kafka_group_name = 'ch_analytics_outbox_events',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_outbox_events TO analytics.ingest_dlq AS
SELECT 'outbox_events' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_outbox_events WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_outbox_events TO analytics.domain_events AS
SELECT
    association_id,
    event_id,
    aggregate_type,
    aggregate_id,
    event_type,
    coalesce(payload, '{}') AS payload,
    parseDateTime64BestEffort(occurred_at, 3, 'UTC') AS occurred_at,
    if(__deleted = 'true', 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_outbox_events
WHERE _error = '';

-- ---------------------------------------------------------------------------
-- audit_logs -> audit_logs  (append-only; association_id NULL => 0 = platform)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS analytics.kafka_audit_logs
(
    id                          UInt64,
    association_id              Nullable(UInt64),
    actor_user_id               Nullable(UInt64),
    actor_scope                 String,
    on_behalf_of_association_id Nullable(UInt64),
    action                      String,
    subject_type                String,
    subject_id                  Nullable(UInt64),
    request_id                  Nullable(String),
    ip                          Nullable(String),
    user_agent                  Nullable(String),
    changes                     Nullable(String),
    created_at                  String,
    __deleted                   String,
    __lsn                       UInt64
)
ENGINE = Kafka
SETTINGS kafka_broker_list = 'kafka:9092',
         kafka_topic_list = 'cdc.public.audit_logs',
         kafka_group_name = 'ch_analytics_audit_logs',
         kafka_format = 'JSONEachRow',
         kafka_num_consumers = 2,
         kafka_handle_error_mode = 'stream';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_dlq_audit_logs TO analytics.ingest_dlq AS
SELECT 'audit_logs' AS source, _error AS error, _raw_message AS raw, now() AS received_at
FROM analytics.kafka_audit_logs WHERE _error != '';

CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_ingest_audit_logs TO analytics.audit_logs AS
SELECT
    coalesce(association_id, toUInt64(0)) AS association_id,
    id AS audit_id,
    coalesce(actor_user_id, toUInt64(0)) AS actor_user_id,
    actor_scope,
    coalesce(on_behalf_of_association_id, toUInt64(0)) AS on_behalf_of_association_id,
    action,
    subject_type,
    coalesce(subject_id, toUInt64(0)) AS subject_id,
    coalesce(request_id, '') AS request_id,
    coalesce(ip, '') AS ip,
    coalesce(user_agent, '') AS user_agent,
    coalesce(changes, '') AS changes,
    parseDateTime64BestEffort(created_at, 3, 'UTC') AS created_at,
    if(__deleted = 'true', 1, 0) AS is_deleted,
    __lsn AS _version
FROM analytics.kafka_audit_logs
WHERE _error = '';

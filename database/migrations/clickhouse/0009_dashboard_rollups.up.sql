-- ADR-0002: rollups the dashboard contract (app/contracts/analytics.go) needs and 0005 lacks.
-- New tables + MVs only; frozen 0001-0008 are untouched. Backfill runs with ingestion paused
-- (Kafka Connect sink stopped), otherwise rows inserted between MV creation and backfill count twice.

-- Q3: funnel by ISSUE day with money, refunds and a time-to-pay sum (for the average).
CREATE TABLE altamkeen.agg_bond_funnel_v2
(
    association_id     UInt64,
    issued_day         Date,
    channel            LowCardinality(String),
    currency           LowCardinality(String),
    issued             SimpleAggregateFunction(sum, UInt64),
    paid               SimpleAggregateFunction(sum, UInt64),
    cancelled          SimpleAggregateFunction(sum, UInt64),
    refunded           SimpleAggregateFunction(sum, UInt64),
    issued_amount      SimpleAggregateFunction(sum, Int64),
    paid_amount        SimpleAggregateFunction(sum, Int64),
    time_to_pay_sum_s  SimpleAggregateFunction(sum, Float64),
    time_to_pay_s      AggregateFunction(quantilesTDigest(0.5, 0.9), Float64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYear(issued_day)
ORDER BY (association_id, issued_day, channel, currency)
TTL issued_day + INTERVAL 10 YEAR DELETE;

CREATE MATERIALIZED VIEW altamkeen.mv_bond_funnel_v2 TO altamkeen.agg_bond_funnel_v2 AS
SELECT
    association_id,
    toDate(issued_at, 'Asia/Riyadh')                                        AS issued_day,
    channel,
    currency,
    countIf(event_type = 'issued')                                          AS issued,
    countIf(event_type = 'paid')                                            AS paid,
    countIf(event_type = 'cancelled')                                       AS cancelled,
    countIf(event_type = 'refunded')                                        AS refunded,
    sumIf(amount_minor, event_type = 'issued')                              AS issued_amount,
    sumIf(amount_minor, event_type = 'paid')                                AS paid_amount,
    sumIf(toFloat64(dateDiff('second', issued_at, event_at)), event_type = 'paid') AS time_to_pay_sum_s,
    quantilesTDigestStateIf(0.5, 0.9)(
        toFloat64(dateDiff('second', issued_at, event_at)), event_type = 'paid') AS time_to_pay_s
FROM altamkeen.fact_bond_events
GROUP BY association_id, issued_day, channel, currency;

-- Q7: paid money per donor x month (cohort amounts; donor_first = min(month)).
CREATE TABLE altamkeen.agg_donor_monthly
(
    association_id  UInt64,
    donor_id        UInt64,
    month           Date,                                   -- toStartOfMonth, Asia/Riyadh
    currency        LowCardinality(String),
    paid_count      SimpleAggregateFunction(sum, UInt64),
    paid_amount     SimpleAggregateFunction(sum, Int64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYear(month)
ORDER BY (association_id, donor_id, month, currency)
TTL month + INTERVAL 10 YEAR DELETE;

CREATE MATERIALIZED VIEW altamkeen.mv_donor_monthly TO altamkeen.agg_donor_monthly AS
SELECT
    association_id,
    donor_id,
    toStartOfMonth(toDate(event_at, 'Asia/Riyadh')) AS month,
    currency,
    count()                                        AS paid_count,
    sum(amount_minor)                              AS paid_amount
FROM altamkeen.fact_bond_events
WHERE event_type = 'paid'
GROUP BY association_id, donor_id, month, currency;

-- Backfill from existing facts (no-op on a fresh database).
INSERT INTO altamkeen.agg_bond_funnel_v2
SELECT association_id, toDate(issued_at, 'Asia/Riyadh') AS issued_day, channel, currency,
       countIf(event_type = 'issued'), countIf(event_type = 'paid'),
       countIf(event_type = 'cancelled'), countIf(event_type = 'refunded'),
       sumIf(amount_minor, event_type = 'issued'), sumIf(amount_minor, event_type = 'paid'),
       sumIf(toFloat64(dateDiff('second', issued_at, event_at)), event_type = 'paid'),
       quantilesTDigestStateIf(0.5, 0.9)(toFloat64(dateDiff('second', issued_at, event_at)), event_type = 'paid')
FROM altamkeen.fact_bond_events FINAL
GROUP BY association_id, issued_day, channel, currency;

INSERT INTO altamkeen.agg_donor_monthly
SELECT association_id, donor_id, toStartOfMonth(toDate(event_at, 'Asia/Riyadh')) AS month, currency,
       count(), sum(amount_minor)
FROM altamkeen.fact_bond_events FINAL
WHERE event_type = 'paid'
GROUP BY association_id, donor_id, month, currency;

-- Pre-aggregated rollups (targets of the incremental MVs in 0006).
-- Sums: SimpleAggregateFunction(sum). Distinct / percentiles: AggregateFunction states (merge at query time).

-- Q1, Q4, Q8: donations by association x local day x currency x channel
CREATE TABLE altamkeen.agg_donations_daily
(
    association_id         UInt64,
    day                    Date,
    currency               LowCardinality(String),
    channel                LowCardinality(String),
    issued_count           SimpleAggregateFunction(sum, UInt64),
    issued_amount          SimpleAggregateFunction(sum, Int64),
    paid_count             SimpleAggregateFunction(sum, UInt64),
    paid_amount            SimpleAggregateFunction(sum, Int64),
    cancelled_count        SimpleAggregateFunction(sum, UInt64),
    cancelled_amount       SimpleAggregateFunction(sum, Int64),
    refunded_count         SimpleAggregateFunction(sum, UInt64),
    paid_donors            AggregateFunction(uniqCombined64, UInt64),
    paid_amount_quantiles  AggregateFunction(quantilesTDigest(0.5, 0.9, 0.99), Int64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYear(day)
ORDER BY (association_id, day, currency, channel)
TTL day + INTERVAL 10 YEAR DELETE;

-- Q2: cause progress and top causes (allocation level, so multi-line bonds split correctly)
CREATE TABLE altamkeen.agg_cause_daily
(
    association_id   UInt64,
    cause_id         UInt64,                      -- 0 = general donation
    day              Date,
    currency         LowCardinality(String),
    paid_lines       SimpleAggregateFunction(sum, UInt64),
    paid_amount      SimpleAggregateFunction(sum, Int64),
    refunded_amount  SimpleAggregateFunction(sum, Int64),
    donors           AggregateFunction(uniqCombined64, UInt64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYear(day)
ORDER BY (association_id, cause_id, day, currency)
TTL day + INTERVAL 10 YEAR DELETE;

-- Q3: bond funnel by ISSUE-day cohort (late payments still land in their issue day)
CREATE TABLE altamkeen.agg_bond_funnel_daily
(
    association_id   UInt64,
    issued_day       Date,
    channel          LowCardinality(String),
    issued           SimpleAggregateFunction(sum, UInt64),
    paid             SimpleAggregateFunction(sum, UInt64),
    cancelled        SimpleAggregateFunction(sum, UInt64),
    time_to_pay_s    AggregateFunction(quantilesTDigest(0.5, 0.9), Float64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYear(issued_day)
ORDER BY (association_id, issued_day, channel)
TTL issued_day + INTERVAL 10 YEAR DELETE;

-- Q5 (last hours/days, ops view): hourly, 25 months
CREATE TABLE altamkeen.agg_payment_outcomes_hourly
(
    association_id  UInt64,
    hour            DateTime('Asia/Riyadh'),
    kind            Enum8('charge' = 1, 'refund' = 2),
    method          LowCardinality(String),
    provider        LowCardinality(String),
    status          Enum8('succeeded' = 1, 'failed' = 2, 'voided' = 3),
    failure_code    LowCardinality(String),
    currency        LowCardinality(String),
    attempts        SimpleAggregateFunction(sum, UInt64),
    amount          SimpleAggregateFunction(sum, Int64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(hour)
ORDER BY (association_id, hour, kind, method, provider, status, failure_code, currency)
TTL hour + INTERVAL 25 MONTH DELETE;

-- Q5 (long range) and Q6: daily, 10 years
CREATE TABLE altamkeen.agg_payment_outcomes_daily
(
    association_id  UInt64,
    day             Date,
    kind            Enum8('charge' = 1, 'refund' = 2),
    method          LowCardinality(String),
    provider        LowCardinality(String),
    status          Enum8('succeeded' = 1, 'failed' = 2, 'voided' = 3),
    failure_code    LowCardinality(String),
    currency        LowCardinality(String),
    attempts        SimpleAggregateFunction(sum, UInt64),
    amount          SimpleAggregateFunction(sum, Int64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYear(day)
ORDER BY (association_id, day, kind, method, provider, status, failure_code, currency)
TTL day + INTERVAL 10 YEAR DELETE;

-- Q7: donor activity for cohorts / retention (one row per donor after merges)
CREATE TABLE altamkeen.agg_donor_activity
(
    association_id  UInt64,
    donor_id        UInt64,
    first_paid_at   SimpleAggregateFunction(min, DateTime64(3, 'UTC')),
    last_paid_at    SimpleAggregateFunction(max, DateTime64(3, 'UTC')),
    paid_count      SimpleAggregateFunction(sum, UInt64),
    active_months   AggregateFunction(groupBitmap, UInt32)        -- toRelativeMonthNum, Asia/Riyadh
)
ENGINE = AggregatingMergeTree
ORDER BY (association_id, donor_id);

-- Q9: marketer performance and commissions (fed by two MVs)
CREATE TABLE altamkeen.agg_marketer_daily
(
    association_id        UInt64,
    marketer_id           UInt64,
    day                   Date,
    currency              LowCardinality(String),
    bonds_paid            SimpleAggregateFunction(sum, UInt64),
    paid_amount           SimpleAggregateFunction(sum, Int64),
    commission_accrued    SimpleAggregateFunction(sum, Int64),
    commission_settled    SimpleAggregateFunction(sum, Int64),
    commission_cancelled  SimpleAggregateFunction(sum, Int64),
    INDEX idx_marketer marketer_id TYPE bloom_filter(0.01) GRANULARITY 1
)
ENGINE = AggregatingMergeTree
PARTITION BY toYear(day)
ORDER BY (association_id, marketer_id, day, currency)
TTL day + INTERVAL 10 YEAR DELETE;

-- Q10: audit activity and operator access
CREATE TABLE altamkeen.agg_audit_hourly
(
    effective_association_id  UInt64,
    hour                      DateTime('Asia/Riyadh'),
    action                    LowCardinality(String),
    actor_scope               Enum8('platform' = 1, 'association' = 2, 'system' = 3),
    events                    SimpleAggregateFunction(sum, UInt64),
    operator_events           SimpleAggregateFunction(sum, UInt64),
    actors                    AggregateFunction(uniqCombined64, UInt64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(hour)
ORDER BY (effective_association_id, hour, action, actor_scope)
TTL hour + INTERVAL 10 YEAR DELETE;

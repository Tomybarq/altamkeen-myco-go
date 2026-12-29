-- Incremental MVs: computed per inserted block, so dashboards never re-scan facts.
-- Buckets are derived from event_at here (not from the fact's event_date) so they don't depend on ingest defaults.

CREATE MATERIALIZED VIEW altamkeen.mv_donations_daily TO altamkeen.agg_donations_daily AS
SELECT
    association_id,
    toDate(event_at, 'Asia/Riyadh')                                   AS day,
    currency,
    channel,
    countIf(event_type = 'issued')                                    AS issued_count,
    sumIf(amount_minor, event_type = 'issued')                        AS issued_amount,
    countIf(event_type = 'paid')                                      AS paid_count,
    sumIf(amount_minor, event_type = 'paid')                          AS paid_amount,
    countIf(event_type = 'cancelled')                                 AS cancelled_count,
    sumIf(amount_minor, event_type = 'cancelled')                     AS cancelled_amount,
    countIf(event_type = 'refunded')                                  AS refunded_count,
    uniqCombined64StateIf(donor_id, event_type = 'paid')              AS paid_donors,
    quantilesTDigestStateIf(0.5, 0.9, 0.99)(amount_minor, event_type = 'paid') AS paid_amount_quantiles
FROM altamkeen.fact_bond_events
GROUP BY association_id, day, currency, channel;

CREATE MATERIALIZED VIEW altamkeen.mv_cause_daily TO altamkeen.agg_cause_daily AS
SELECT
    association_id,
    tupleElement(alloc, 'cause_id')                                   AS cause_id,
    toDate(event_at, 'Asia/Riyadh')                                   AS day,
    currency,
    countIf(event_type = 'paid')                                      AS paid_lines,
    sumIf(tupleElement(alloc, 'amount_minor'), event_type = 'paid')   AS paid_amount,
    sumIf(tupleElement(alloc, 'amount_minor'), event_type = 'refunded') AS refunded_amount,
    uniqCombined64StateIf(donor_id, event_type = 'paid')              AS donors
FROM altamkeen.fact_bond_events
ARRAY JOIN allocations AS alloc
WHERE event_type IN ('paid', 'refunded')
GROUP BY association_id, cause_id, day, currency;

CREATE MATERIALIZED VIEW altamkeen.mv_bond_funnel_daily TO altamkeen.agg_bond_funnel_daily AS
SELECT
    association_id,
    toDate(issued_at, 'Asia/Riyadh')                                  AS issued_day,
    channel,
    countIf(event_type = 'issued')                                    AS issued,
    countIf(event_type = 'paid')                                      AS paid,
    countIf(event_type = 'cancelled')                                 AS cancelled,
    quantilesTDigestStateIf(0.5, 0.9)(
        toFloat64(dateDiff('second', issued_at, event_at)), event_type = 'paid') AS time_to_pay_s
FROM altamkeen.fact_bond_events
WHERE event_type IN ('issued', 'paid', 'cancelled')
GROUP BY association_id, issued_day, channel;

CREATE MATERIALIZED VIEW altamkeen.mv_payment_outcomes_hourly TO altamkeen.agg_payment_outcomes_hourly AS
SELECT
    association_id,
    toDateTime(toStartOfHour(toDateTime(event_at, 'Asia/Riyadh')), 'Asia/Riyadh') AS hour,
    kind, method, provider, status, failure_code, currency,
    count()            AS attempts,
    sum(amount_minor)  AS amount
FROM altamkeen.fact_payment_outcomes
GROUP BY association_id, hour, kind, method, provider, status, failure_code, currency;

CREATE MATERIALIZED VIEW altamkeen.mv_payment_outcomes_daily TO altamkeen.agg_payment_outcomes_daily AS
SELECT
    association_id,
    toDate(event_at, 'Asia/Riyadh') AS day,
    kind, method, provider, status, failure_code, currency,
    count()            AS attempts,
    sum(amount_minor)  AS amount
FROM altamkeen.fact_payment_outcomes
GROUP BY association_id, day, kind, method, provider, status, failure_code, currency;

CREATE MATERIALIZED VIEW altamkeen.mv_donor_activity TO altamkeen.agg_donor_activity AS
SELECT
    association_id,
    donor_id,
    min(event_at)                                                     AS first_paid_at,
    max(event_at)                                                     AS last_paid_at,
    count()                                                           AS paid_count,
    groupBitmapState(toUInt32(toRelativeMonthNum(toDateTime(event_at, 'Asia/Riyadh')))) AS active_months
FROM altamkeen.fact_bond_events
WHERE event_type = 'paid'
GROUP BY association_id, donor_id;

CREATE MATERIALIZED VIEW altamkeen.mv_marketer_bonds_daily TO altamkeen.agg_marketer_daily AS
SELECT
    association_id,
    marketer_id,
    toDate(event_at, 'Asia/Riyadh') AS day,
    currency,
    count()                         AS bonds_paid,
    sum(amount_minor)               AS paid_amount,
    toInt64(0)                      AS commission_accrued,
    toInt64(0)                      AS commission_settled,
    toInt64(0)                      AS commission_cancelled
FROM altamkeen.fact_bond_events
WHERE event_type = 'paid' AND marketer_id != 0
GROUP BY association_id, marketer_id, day, currency;

CREATE MATERIALIZED VIEW altamkeen.mv_marketer_commissions_daily TO altamkeen.agg_marketer_daily AS
SELECT
    association_id,
    marketer_id,
    toDate(event_at, 'Asia/Riyadh')                       AS day,
    currency,
    toUInt64(0)                                           AS bonds_paid,
    toInt64(0)                                            AS paid_amount,
    sumIf(amount_minor, event_type = 'accrued')           AS commission_accrued,
    sumIf(amount_minor, event_type = 'settled')           AS commission_settled,
    sumIf(amount_minor, event_type = 'cancelled')         AS commission_cancelled
FROM altamkeen.fact_commission_events
GROUP BY association_id, marketer_id, day, currency;

CREATE MATERIALIZED VIEW altamkeen.mv_audit_hourly TO altamkeen.agg_audit_hourly AS
SELECT
    effective_association_id,
    toDateTime(toStartOfHour(toDateTime(created_at, 'Asia/Riyadh')), 'Asia/Riyadh') AS hour,
    action,
    actor_scope,
    count()                                             AS events,
    countIf(on_behalf_of_association_id != 0)           AS operator_events,
    uniqCombined64State(actor_user_id)                  AS actors
FROM altamkeen.fact_audit
GROUP BY effective_association_id, hour, action, actor_scope;

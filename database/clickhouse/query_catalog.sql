-- Analytical query catalog (ClickHouse query parameters: {name:Type}).
-- These are the ONLY reads behind dashboards/reports. None of them may run on Postgres.
-- Labels (donor/marketer names) are enriched in the app from Postgres by id (bounded IN, <= 100 ids).

-- Q1 Donations over time (association dashboard). Source: agg_donations_daily
SELECT toStartOfMonth(day) AS month, currency,
       sum(paid_count) AS donations, sum(paid_amount) AS collected_minor
FROM altamkeen.agg_donations_daily
WHERE association_id = {assoc:UInt64} AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY month, currency
ORDER BY month, currency;

-- Q1-P Platform total in SAR (platform dashboard), FX via dictionary
SELECT toStartOfMonth(day) AS month,
       toInt64(round(sum(paid_amount * dictGet('altamkeen.dict_fx', 'sar_factor', tuple(currency), day)))) AS collected_sar_minor,
       sum(paid_count) AS donations
FROM altamkeen.agg_donations_daily
WHERE day BETWEEN {from:Date} AND {to:Date}
GROUP BY month
ORDER BY month;

-- Q2 Top causes (net of full refunds). Source: agg_cause_daily
SELECT cause_id,
       dictGet('altamkeen.dict_cause', 'title_ar', ({assoc:UInt64}, cause_id)) AS title_ar,
       currency,
       sum(paid_amount) - sum(refunded_amount) AS net_minor,
       uniqCombined64Merge(donors)             AS donors
FROM altamkeen.agg_cause_daily
WHERE association_id = {assoc:UInt64} AND cause_id != 0 AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY cause_id, currency
ORDER BY net_minor DESC
LIMIT 10;

-- Q2-B Cause progress bar (cause page): collected vs target
SELECT sum(paid_amount) - sum(refunded_amount) AS collected_minor,
       dictGet('altamkeen.dict_cause', 'target_amount_minor', ({assoc:UInt64}, {cause:UInt64})) AS target_minor
FROM altamkeen.agg_cause_daily
WHERE association_id = {assoc:UInt64} AND cause_id = {cause:UInt64};

-- Q3 Bond funnel issued -> paid by issue week, with time-to-pay p50/p90
SELECT toStartOfWeek(issued_day, 6) AS week,              -- weeks start Saturday
       sum(issued) AS bonds_issued, sum(paid) AS bonds_paid, sum(cancelled) AS bonds_cancelled,
       round(sum(paid) / nullIf(sum(issued), 0), 4) AS conversion,
       quantilesTDigestMerge(0.5, 0.9)(time_to_pay_s) AS time_to_pay_p50_p90_s
FROM altamkeen.agg_bond_funnel_daily
WHERE association_id = {assoc:UInt64} AND issued_day BETWEEN {from:Date} AND {to:Date}
GROUP BY week
ORDER BY week;

-- Q4 Average donation and percentiles
SELECT toStartOfMonth(day) AS month, currency,
       round(sum(paid_amount) / nullIf(sum(paid_count), 0)) AS avg_minor,
       quantilesTDigestMerge(0.5, 0.9, 0.99)(paid_amount_quantiles) AS p50_p90_p99_minor
FROM altamkeen.agg_donations_daily
WHERE association_id = {assoc:UInt64} AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY month, currency
ORDER BY month, currency;

-- Q5 Collection success rate, last 24h, by method x provider
SELECT method, provider,
       sumIf(attempts, status = 'succeeded') AS succeeded,
       sum(attempts)                         AS terminal_attempts,
       round(succeeded / nullIf(terminal_attempts, 0), 4) AS success_rate
FROM altamkeen.agg_payment_outcomes_hourly
WHERE association_id = {assoc:UInt64} AND kind = 'charge' AND hour >= now() - INTERVAL 24 HOUR
GROUP BY method, provider
ORDER BY terminal_attempts DESC;

-- Q5-F Top failure codes
SELECT failure_code, sum(attempts) AS failures
FROM altamkeen.agg_payment_outcomes_daily
WHERE association_id = {assoc:UInt64} AND kind = 'charge' AND status = 'failed'
  AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY failure_code
ORDER BY failures DESC
LIMIT 10;

-- Q6 Refund rate (money refunded / money collected), by month
SELECT toStartOfMonth(day) AS month, currency,
       sumIf(amount, kind = 'refund' AND status = 'succeeded') AS refunded_minor,
       sumIf(amount, kind = 'charge' AND status = 'succeeded') AS collected_minor,
       round(refunded_minor / nullIf(collected_minor, 0), 5)   AS refund_rate
FROM altamkeen.agg_payment_outcomes_daily
WHERE association_id = {assoc:UInt64} AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY month, currency
ORDER BY month, currency;

-- Q7 Donor cohorts: first-donation month x months since (retention matrix)
SELECT cohort_month, month_offset, count() AS active_donors
FROM
(
    SELECT donor_id,
           toRelativeMonthNum(toDateTime(min(first_paid_at), 'Asia/Riyadh')) AS cohort_num,
           toStartOfMonth(toDateTime(min(first_paid_at), 'Asia/Riyadh'))     AS cohort_month,
           bitmapToArray(groupBitmapMergeState(active_months))               AS months
    FROM altamkeen.agg_donor_activity
    WHERE association_id = {assoc:UInt64}
    GROUP BY donor_id
)
ARRAY JOIN months AS m
WHERE cohort_month >= {from:Date}
GROUP BY cohort_month, (m - cohort_num) AS month_offset
ORDER BY cohort_month, month_offset;

-- Q8 Active donors per month (approx distinct, ~0.5% error; exact variant = Q8-X)
SELECT toStartOfMonth(day) AS month, uniqCombined64Merge(paid_donors) AS active_donors
FROM altamkeen.agg_donations_daily
WHERE association_id = {assoc:UInt64} AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY month
ORDER BY month;

-- Q8-X Exact distinct donors for regulatory reports (scans facts)
SELECT uniqExact(donor_id) AS donors
FROM altamkeen.fact_bond_events
WHERE association_id = {assoc:UInt64} AND event_type = 'paid' AND event_date BETWEEN {from:Date} AND {to:Date};

-- Q9 Marketer performance and outstanding commission (association view)
SELECT marketer_id, currency,
       sum(bonds_paid) AS bonds_paid, sum(paid_amount) AS paid_minor,
       sum(commission_accrued) AS accrued_minor, sum(commission_settled) AS settled_minor,
       sum(commission_cancelled) AS cancelled_minor,
       accrued_minor - settled_minor - cancelled_minor AS outstanding_minor
FROM altamkeen.agg_marketer_daily
WHERE association_id = {assoc:UInt64} AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY marketer_id, currency
ORDER BY paid_minor DESC
LIMIT 50;

-- Q9-M Marketer portal (own figures across associations; skip index on marketer_id)
SELECT association_id, currency, sum(bonds_paid) AS bonds_paid, sum(paid_amount) AS paid_minor,
       sum(commission_accrued) - sum(commission_settled) - sum(commission_cancelled) AS outstanding_minor
FROM altamkeen.agg_marketer_daily
WHERE marketer_id = {marketer:UInt64} AND day BETWEEN {from:Date} AND {to:Date}
GROUP BY association_id, currency;

-- Q10 Audit activity heatmap (association)
SELECT toDayOfWeek(hour) AS dow, toHour(hour) AS hod, sum(events) AS events
FROM altamkeen.agg_audit_hourly
WHERE effective_association_id = {assoc:UInt64} AND hour >= {from:Date} AND hour < {to:Date} + 1
GROUP BY dow, hod
ORDER BY dow, hod;

-- Q10-O Operator access into associations (platform compliance report)
SELECT effective_association_id, dictGet('altamkeen.dict_association', 'name_ar', effective_association_id) AS association,
       sum(operator_events) AS operator_actions, uniqCombined64Merge(actors) AS operators
FROM altamkeen.agg_audit_hourly
WHERE actor_scope = 'platform' AND hour >= {from:Date} AND hour < {to:Date} + 1
GROUP BY effective_association_id
HAVING operator_actions > 0
ORDER BY operator_actions DESC;

-- Q11 AML: large paid donations in the last 30 days (minmax skip index on amount_minor)
SELECT association_id, bond_id, donor_id, amount_minor, currency, event_at
FROM altamkeen.fact_bond_events
WHERE event_type = 'paid' AND event_date >= today() - 30 AND amount_minor >= {threshold:Int64}
ORDER BY amount_minor DESC
LIMIT 500;

-- R1 Nightly reconciliation (inside ClickHouse only): CDC state vs event facts vs rollups, per day
SELECT d.day, r.paid AS cdc_paid, f.paid AS fact_paid, a.paid AS agg_paid,
       (r.paid = f.paid AND f.paid = a.paid) AS ok
FROM (SELECT arrayJoin(range(toUInt32({from:Date}), toUInt32({to:Date}) + 1)) AS n, toDate(n) AS day) AS d
LEFT JOIN (SELECT toDate(paid_at, 'Asia/Riyadh') AS day, count() AS paid
           FROM altamkeen.raw_donation_bonds FINAL
           WHERE status IN ('paid','refunded') AND paid_at IS NOT NULL
             AND toDate(paid_at, 'Asia/Riyadh') BETWEEN {from:Date} AND {to:Date}
           GROUP BY day) AS r USING day
LEFT JOIN (SELECT toDate(event_at, 'Asia/Riyadh') AS day, count() AS paid
           FROM altamkeen.fact_bond_events FINAL
           WHERE event_type = 'paid' AND event_date BETWEEN {from:Date} - 1 AND {to:Date} + 1
           GROUP BY day) AS f USING day
LEFT JOIN (SELECT day, sum(paid_count) AS paid
           FROM altamkeen.agg_donations_daily
           WHERE day BETWEEN {from:Date} AND {to:Date}
           GROUP BY day) AS a USING day
ORDER BY d.day;

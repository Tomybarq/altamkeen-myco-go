package clickhouse

// This file is the single place where analytical SQL lives. It reads ONLY the
// frozen ClickHouse design (database `altamkeen`, migrations 0001-0009):
// pre-aggregated rollups (agg_*), dictionaries (dict_*) and, for a few bounded
// prefix scans, the append-only facts. Never the raw replicas at volume and
// never Postgres (ADR-0002).
//
// Conventions:
//   - Every value is a bound server-side parameter ({name:Type}); identifiers
//     are constants. No user input is concatenated into SQL.
//   - Reporting days/hours are Asia/Riyadh buckets. A [From, To) range maps to
//     the days toDate(From) .. toDate(To - 1ms) in Asia/Riyadh.
//   - Money is returned in the association's default currency (dict_association),
//     converted per day with dict_fx (Decimal128, never Float). Distribution
//     statistics (Q4 percentiles, min, max) use donations already in that
//     currency only, because merged t-digests cannot be converted.
//   - Q2 money is in the cause's own currency.
//   - No alias reuses a column name that is aggregated in the same SELECT
//     (ClickHouse 24 analyzer rejects `sum(paid) AS paid`, see ADR-0002).
//   - Person names never come from ClickHouse (PDPL): marketer_name is ''
//     and is filled by the application from Postgres by id.

import "strings"

const (
	// tz is the platform reporting timezone used by every rollup bucket.
	tz = `'Asia/Riyadh'`

	// baseCcy is the association's default currency.
	baseCcy = `dictGet('altamkeen.dict_association', 'default_currency', {assoc:UInt64})`

	// causeCcy is the cause's currency for Q2.
	causeCcy = `dictGet('altamkeen.dict_cause', 'currency', tuple({assoc:UInt64}, cause_id))`

	fromDay = `toDate({from:DateTime64(3)}, ` + tz + `)`
	toDay   = `toDate({to:DateTime64(3)} - toIntervalMillisecond(1), ` + tz + `)`
)

// fx converts amount (Int64 minor units of ccy on day) into minor units of
// target, as Decimal128(4). sar_factor turns one minor unit into SAR minor
// units; a missing source rate yields 0 and a missing target rate is clamped
// so the query never divides by zero (R1 reconciliation flags FX gaps).
func fx(amount, ccy, day, target string) string {
	r := strings.NewReplacer("$A", amount, "$C", ccy, "$D", day, "$T", target)
	return r.Replace(`if(toString($C) = $T, toDecimal128($A, 4),
   toDecimal128(
     toDecimal128(toDecimal128($A, 0) * dictGetOrDefault('altamkeen.dict_fx', 'sar_factor', tuple(toString($C)), $D, toDecimal64(0, 9)), 9)
     / greatest(dictGetOrDefault('altamkeen.dict_fx', 'sar_factor', tuple($T), $D, toDecimal64(0, 9)), toDecimal64(0.000000001, 9)),
   4))`)
}

// money sums fx(...) and returns Int64 minor units.
func money(amount, ccy, day, target string) string {
	return `toInt64(round(sum(` + fx(amount, ccy, day, target) + `)))`
}

// moneyIf is money restricted by cond.
func moneyIf(amount, ccy, day, target, cond string) string {
	return `toInt64(round(sumIf(` + fx(amount, ccy, day, target) + `, ` + cond + `)))`
}

var (
	// qDailyDonations is Q1 (day x currency x channel). Columns for
	// analytics.ScanDonationPoint: day, currency, channel, bonds, donors, amount_minor.
	qDailyDonations = `
SELECT day,
       toString(currency)                        AS ccy,
       toString(channel)                         AS chan,
       toUInt64(sum(paid_count))                 AS bonds,
       toUInt64(uniqCombined64Merge(paid_donors)) AS donors,
       toInt64(sum(paid_amount))                 AS amount_minor
FROM altamkeen.agg_donations_daily
WHERE association_id = {assoc:UInt64}
  AND day >= ` + fromDay + ` AND day <= ` + toDay + `
GROUP BY day, ccy, chan
HAVING bonds > 0
ORDER BY day, ccy, chan`

	// qMonthlyDonations is Q1 per month for the trailing window.
	qMonthlyDonations = `
SELECT toStartOfMonth(day)                       AS month,
       toString(currency)                        AS ccy,
       toString(channel)                         AS chan,
       toUInt64(sum(paid_count))                 AS bonds,
       toUInt64(uniqCombined64Merge(paid_donors)) AS donors,
       toInt64(sum(paid_amount))                 AS amount_minor
FROM altamkeen.agg_donations_daily
WHERE association_id = {assoc:UInt64}
  AND day >= ` + fromDay + `
GROUP BY month, ccy, chan
HAVING bonds > 0
ORDER BY month, ccy, chan`

	// qCauseProgress is Q2: causes ranked by net raised (paid - refunded) in the
	// window, labels and targets from dict_cause. Columns for
	// analytics.ScanCauseProgress.
	qCauseProgress = `
SELECT r.cause_id                                                              AS cause_id,
       dictGet('altamkeen.dict_cause', 'title_ar', tuple({assoc:UInt64}, r.cause_id)) AS title_ar,
       dictGet('altamkeen.dict_cause', 'title_en', tuple({assoc:UInt64}, r.cause_id)) AS title_en,
       dictGet('altamkeen.dict_cause', 'category', tuple({assoc:UInt64}, r.cause_id)) AS category,
       dictGet('altamkeen.dict_cause', 'currency', tuple({assoc:UInt64}, r.cause_id)) AS cause_currency,
       dictGet('altamkeen.dict_cause', 'target_amount_minor', tuple({assoc:UInt64}, r.cause_id)) AS target_minor,
       toUInt8(target_minor > 0)                                               AS has_target,
       r.raised_minor                                                          AS raised_minor,
       r.donations                                                             AS donations,
       if(target_minor > 0, round(100.0 * r.raised_minor / target_minor, 2), toFloat64(0)) AS progress_pct
FROM (
    SELECT cause_id,
           ` + money(`paid_amount - refunded_amount`, `currency`, `day`, causeCcy) + ` AS raised_minor,
           toUInt64(sum(paid_lines))                                           AS donations
    FROM altamkeen.agg_cause_daily
    WHERE association_id = {assoc:UInt64}
      AND cause_id != 0
      AND day >= ` + fromDay + ` AND day <= ` + toDay + `
      AND dictHas('altamkeen.dict_cause', tuple({assoc:UInt64}, cause_id))
    GROUP BY cause_id
) AS r
ORDER BY raised_minor DESC, cause_id
LIMIT {lim:UInt32}`

	// qCauseProgressByID is Q2 for one cause over all time (cause page bar).
	// Returns no row when the cause is not in dict_cause.
	qCauseProgressByID = `
SELECT {cause:UInt64}                                                          AS cause_id,
       dictGet('altamkeen.dict_cause', 'title_ar', tuple({assoc:UInt64}, {cause:UInt64})) AS title_ar,
       dictGet('altamkeen.dict_cause', 'title_en', tuple({assoc:UInt64}, {cause:UInt64})) AS title_en,
       dictGet('altamkeen.dict_cause', 'category', tuple({assoc:UInt64}, {cause:UInt64})) AS category,
       dictGet('altamkeen.dict_cause', 'currency', tuple({assoc:UInt64}, {cause:UInt64})) AS cause_currency,
       dictGet('altamkeen.dict_cause', 'target_amount_minor', tuple({assoc:UInt64}, {cause:UInt64})) AS target_minor,
       toUInt8(target_minor > 0)                                               AS has_target,
       r.raised_minor                                                          AS raised_minor,
       r.donations                                                             AS donations,
       if(target_minor > 0, round(100.0 * r.raised_minor / target_minor, 2), toFloat64(0)) AS progress_pct
FROM (
    SELECT ` + money(`paid_amount - refunded_amount`, `currency`, `day`, causeCcy) + ` AS raised_minor,
           toUInt64(sum(paid_lines))                                           AS donations
    FROM altamkeen.agg_cause_daily
    WHERE association_id = {assoc:UInt64} AND cause_id = {cause:UInt64}
) AS r
WHERE dictHas('altamkeen.dict_cause', tuple({assoc:UInt64}, {cause:UInt64}))`

	// qBondFunnel is Q3 for bonds ISSUED in the window (agg_bond_funnel_v2).
	// Columns for analytics.ScanBondFunnel.
	qBondFunnel = `
SELECT toUInt64(sum(issued))                     AS n_issued,
       toUInt64(sum(paid))                       AS n_paid,
       toUInt64(sum(cancelled))                  AS n_cancelled,
       toUInt64(sum(refunded))                   AS n_refunded,
       ` + money(`issued_amount`, `currency`, `issued_day`, baseCcy) + ` AS issued_minor,
       ` + money(`paid_amount`, `currency`, `issued_day`, baseCcy) + `   AS paid_minor,
       if(n_issued = 0, toFloat64(0), round(100.0 * n_paid / n_issued, 2)) AS paid_conversion_pct,
       if(n_paid = 0, toFloat64(0), sum(time_to_pay_sum_s) / n_paid)   AS avg_time_to_pay_sec,
       if(n_paid = 0, toFloat64(0), toFloat64(arrayElement(quantilesTDigestMerge(0.5, 0.9)(time_to_pay_s), 1))) AS p50_time_to_pay_sec,
       if(n_paid = 0, toFloat64(0), toFloat64(arrayElement(quantilesTDigestMerge(0.5, 0.9)(time_to_pay_s), 2))) AS p90_time_to_pay_sec
FROM altamkeen.agg_bond_funnel_v2
WHERE association_id = {assoc:UInt64}
  AND issued_day >= ` + fromDay + ` AND issued_day <= ` + toDay

	// qDonationStats is Q4 in the association's default currency. Percentiles
	// from merged t-digests; min/max from a primary-key prefix scan of the facts.
	qDonationStats = `
SELECT a.n_donations, a.total_minor, a.avg_minor, a.p50_minor, a.p90_minor, a.p99_minor,
       b.min_minor, b.max_minor
FROM (
    SELECT toUInt64(sum(paid_count))          AS n_donations,
           toInt64(sum(paid_amount))          AS total_minor,
           if(n_donations = 0, toFloat64(0), total_minor / n_donations) AS avg_minor,
           if(n_donations = 0, toFloat64(0), toFloat64(arrayElement(quantilesTDigestMerge(0.5, 0.9, 0.99)(paid_amount_quantiles), 1))) AS p50_minor,
           if(n_donations = 0, toFloat64(0), toFloat64(arrayElement(quantilesTDigestMerge(0.5, 0.9, 0.99)(paid_amount_quantiles), 2))) AS p90_minor,
           if(n_donations = 0, toFloat64(0), toFloat64(arrayElement(quantilesTDigestMerge(0.5, 0.9, 0.99)(paid_amount_quantiles), 3))) AS p99_minor
    FROM altamkeen.agg_donations_daily
    WHERE association_id = {assoc:UInt64}
      AND toString(currency) = ` + baseCcy + `
      AND day >= ` + fromDay + ` AND day <= ` + toDay + `
) AS a
CROSS JOIN (
    SELECT toInt64(min(amount_minor)) AS min_minor,
           toInt64(max(amount_minor)) AS max_minor
    FROM altamkeen.fact_bond_events
    WHERE association_id = {assoc:UInt64}
      AND event_date >= ` + fromDay + ` AND event_date <= ` + toDay + `
      AND event_type = 'paid'
      AND toString(currency) = ` + baseCcy + `
) AS b`

	// qPaymentHealth is Q5: charges by method x provider x hour of day (hourly
	// rollup, kept 25 months). Columns for analytics.ScanPaymentHealthRow.
	qPaymentHealth = `
SELECT toString(method)                                   AS pay_method,
       toString(provider)                                 AS pay_provider,
       toUInt8(toHour(hour))                              AS hod,
       toUInt64(sum(attempts))                            AS n_attempts,
       toUInt64(sumIf(attempts, status = 'succeeded'))    AS n_succeeded,
       toUInt64(sumIf(attempts, status = 'failed'))       AS n_failed,
       if(n_attempts = 0, toFloat64(0), round(100.0 * n_succeeded / n_attempts, 2)) AS success_pct,
       ` + moneyIf(`amount`, `currency`, `toDate(hour)`, baseCcy, `status = 'succeeded'`) + ` AS amount_minor
FROM altamkeen.agg_payment_outcomes_hourly
WHERE association_id = {assoc:UInt64}
  AND kind = 'charge'
  AND hour >= toDateTime({from:DateTime64(3)}) AND hour < toDateTime({to:DateTime64(3)})
GROUP BY pay_method, pay_provider, hod
ORDER BY pay_method, pay_provider, hod`

	// qRefundRate is Q6: refunds requested in the window (status from the CDC
	// replica, ~2% of bonds) over succeeded charge volume (daily rollup).
	qRefundRate = `
SELECT r.n_refunds, r.refunded_minor, r.n_pending, r.n_rejected,
       p.n_captured, p.captured_minor,
       if(p.captured_minor = 0, toFloat64(0), round(100.0 * r.refunded_minor / p.captured_minor, 2)) AS refund_rate_pct
FROM (
    SELECT toUInt64(countIf(status = 'processed'))                 AS n_refunds,
           ` + moneyIf(`amount_minor`, `currency`, `toDate(requested_at, `+tz+`)`, baseCcy, `status = 'processed'`) + ` AS refunded_minor,
           toUInt64(countIf(status IN ('requested', 'approved')))  AS n_pending,
           toUInt64(countIf(status = 'rejected'))                  AS n_rejected
    FROM altamkeen.raw_refunds FINAL
    WHERE association_id = {assoc:UInt64}
      AND requested_at >= {from:DateTime64(3)} AND requested_at < {to:DateTime64(3)}
      AND _is_deleted = 0
) AS r
CROSS JOIN (
    SELECT toUInt64(sumIf(attempts, status = 'succeeded'))         AS n_captured,
           ` + moneyIf(`amount`, `currency`, `day`, baseCcy, `status = 'succeeded'`) + ` AS captured_minor
    FROM altamkeen.agg_payment_outcomes_daily
    WHERE association_id = {assoc:UInt64}
      AND kind = 'charge'
      AND day >= ` + fromDay + ` AND day <= ` + toDay + `
) AS p`

	// qDonorRetention is Q7: first-paid-month cohorts (all time) and activity
	// in the window, from agg_donor_monthly. Columns for
	// analytics.ScanDonorCohort (month_offset is Int64).
	qDonorRetention = `
WITH donor_first AS (
    SELECT donor_id, min(month) AS cohort_month
    FROM altamkeen.agg_donor_monthly
    WHERE association_id = {assoc:UInt64}
    GROUP BY donor_id
),
activity AS (
    SELECT donor_id, month AS active_month,
           ` + money(`paid_amount`, `currency`, `month`, baseCcy) + ` AS month_minor
    FROM altamkeen.agg_donor_monthly
    WHERE association_id = {assoc:UInt64}
      AND month >= toStartOfMonth(` + fromDay + `) AND month <= ` + toDay + `
    GROUP BY donor_id, active_month
),
cohorts AS (
    SELECT cohort_month AS c_month, toUInt64(count()) AS c_size
    FROM donor_first
    WHERE cohort_month >= toStartOfMonth(` + fromDay + `)
    GROUP BY c_month
)
SELECT f.cohort_month                                                   AS cohort_month,
       toInt64(dateDiff('month', f.cohort_month, a.active_month))       AS month_offset,
       toUInt64(uniqExact(a.donor_id))                                  AS n_donors,
       toInt64(sum(a.month_minor))                                      AS amount_minor,
       any(c.c_size)                                                    AS cohort_size,
       if(cohort_size = 0, toFloat64(0), round(100.0 * n_donors / cohort_size, 2)) AS retention_pct
FROM activity AS a
INNER JOIN donor_first AS f ON f.donor_id = a.donor_id
INNER JOIN cohorts AS c ON c.c_month = f.cohort_month
GROUP BY cohort_month, month_offset
ORDER BY cohort_month, month_offset`

	// qActiveDonors is Q8: active donors per day (merged HLL states) and
	// first-time donors per day (min first_paid_at per donor).
	qActiveDonors = `
WITH new_by_day AS (
    SELECT first_day, toUInt64(count()) AS n_new
    FROM (
        SELECT donor_id, toDate(min(first_paid_at), ` + tz + `) AS first_day
        FROM altamkeen.agg_donor_activity
        WHERE association_id = {assoc:UInt64}
        GROUP BY donor_id
    )
    WHERE first_day >= ` + fromDay + ` AND first_day <= ` + toDay + `
    GROUP BY first_day
)
SELECT d.day AS day, d.n_active AS active_donors, n.n_new AS new_donors
FROM (
    SELECT day, toUInt64(uniqCombined64Merge(paid_donors)) AS n_active, sum(paid_count) AS n_paid
    FROM altamkeen.agg_donations_daily
    WHERE association_id = {assoc:UInt64}
      AND day >= ` + fromDay + ` AND day <= ` + toDay + `
    GROUP BY day
    HAVING n_paid > 0
) AS d
LEFT JOIN new_by_day AS n ON n.first_day = d.day
ORDER BY day`

	// qMarketerPerformance is Q9 from agg_marketer_daily; entries = accruals in
	// the window (primary-key prefix scan of the commission facts).
	qMarketerPerformance = `
SELECT m.marketer_id                                         AS marketer_id,
       ''                                                    AS marketer_name,
       m.n_bonds                                             AS bonds,
       m.donation_minor                                      AS donation_minor,
       m.accrued_minor                                       AS accrued_minor,
       m.settled_minor                                       AS settled_minor,
       m.cancelled_minor                                     AS cancelled_minor,
       m.accrued_minor - m.settled_minor - m.cancelled_minor AS outstanding_minor,
       e.n_entries                                           AS entries
FROM (
    SELECT marketer_id,
           toUInt64(sum(bonds_paid))                                            AS n_bonds,
           ` + money(`paid_amount`, `currency`, `day`, baseCcy) + `          AS donation_minor,
           ` + money(`commission_accrued`, `currency`, `day`, baseCcy) + `   AS accrued_minor,
           ` + money(`commission_settled`, `currency`, `day`, baseCcy) + `   AS settled_minor,
           ` + money(`commission_cancelled`, `currency`, `day`, baseCcy) + ` AS cancelled_minor
    FROM altamkeen.agg_marketer_daily
    WHERE association_id = {assoc:UInt64}
      AND day >= ` + fromDay + ` AND day <= ` + toDay + `
    GROUP BY marketer_id
) AS m
LEFT JOIN (
    SELECT marketer_id, toUInt64(count()) AS n_entries
    FROM altamkeen.fact_commission_events
    WHERE association_id = {assoc:UInt64}
      AND event_date >= ` + fromDay + ` AND event_date <= ` + toDay + `
      AND event_type = 'accrued'
    GROUP BY marketer_id
) AS e ON e.marketer_id = m.marketer_id
ORDER BY accrued_minor DESC, marketer_id`

	// qAuditActivity is Q10: day x actor scope x action for the association's
	// own trail plus operators acting on its behalf (effective association).
	qAuditActivity = `
SELECT toDate(hour)                                AS day,
       toString(actor_scope)                       AS scope,
       toString(action)                            AS act,
       toUInt64(sum(events))                       AS n_events,
       toUInt64(uniqCombined64Merge(actors))       AS n_actors
FROM altamkeen.agg_audit_hourly
WHERE effective_association_id = {assoc:UInt64}
  AND hour >= toDateTime({from:DateTime64(3)}) AND hour < toDateTime({to:DateTime64(3)})
GROUP BY day, scope, act
ORDER BY day, n_events DESC, scope, act`

	// qOperatorAccess is Q10 (platform view): platform operators acting inside
	// associations, from the audit fact (bounded by time, platform scope only).
	qOperatorAccess = `
SELECT o.assoc_id                                                                  AS association_id,
       dictGetOrDefault('altamkeen.dict_association', 'name_ar', o.assoc_id, '')    AS association_name,
       o.actor_user_id                                                             AS operator_user_id,
       o.n_actions                                                                 AS actions,
       o.last_at                                                                   AS last_action_at
FROM (
    SELECT on_behalf_of_association_id AS assoc_id,
           actor_user_id,
           toUInt64(count())           AS n_actions,
           max(created_at)             AS last_at
    FROM altamkeen.fact_audit FINAL
    WHERE actor_scope = 'platform'
      AND on_behalf_of_association_id != 0
      AND created_at >= {from:DateTime64(3)} AND created_at < {to:DateTime64(3)}
    GROUP BY assoc_id, actor_user_id
) AS o
ORDER BY actions DESC, association_id, operator_user_id
LIMIT {lim:UInt32}`
)

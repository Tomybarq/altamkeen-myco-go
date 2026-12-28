package clickhouse

// This file is the single place where analytical SQL lives (docs/02 §7,
// Q1–Q10 for the donations domain). Identifiers are compile-time constants;
// every value is a bound parameter placeholder ({name:Type}) supplied by the
// repository. No string concatenation of user input ever reaches ClickHouse.
//
// Notes on conventions used across the catalog:
//   - Mutable snapshots (dim_*, donation_bonds, payments, refunds,
//     commission_entries) are ReplacingMergeTree and are read through `FINAL`.
//     To combine FINAL with partition pruning the driver sets
//     `do_not_merge_across_partitions_select_final = 1` on those queries, and
//     FINAL tables are wrapped in subqueries so aliases stay unambiguous.
//   - Append-only facts (bond_items, audit_logs) are read without FINAL.
//   - "Paid bond" means paid_at is set. NULL timestamps are stored as the zero
//     sentinel toDateTime64(0, 3, 'UTC'), hence the `!= toDateTime64(0, ...)`
//     predicates below.
//   - Time ranges on DateTime64(3) facts are half-open:
//     {from:DateTime64(3)} <= t < {to:DateTime64(3)}.
//   - Ratios and percentiles are wrapped in `if(count() = 0, toFloat64(0), ...)`
//     so empty windows yield 0 rather than NaN; aggregate-only SELECTs without
//     GROUP BY always return exactly one row.
const (
	// qDailyDonations is Q1: paid donations per day × currency × channel.
	qDailyDonations = `
SELECT toStartOfDay(paid_at) AS day,
       currency,
       channel,
       count()                  AS bonds,
       uniqExact(donor_id)      AS donors,
       sum(amount_minor)        AS amount_minor
FROM analytics.donation_bonds FINAL
WHERE association_id = {assoc:UInt64}
  AND paid_at != toDateTime64(0, 3, 'UTC')
  AND paid_at >= {from:DateTime64(3)} AND paid_at < {to:DateTime64(3)}
  AND is_deleted = 0
GROUP BY day, currency, channel
ORDER BY day, currency, channel`

	// qMonthlyDonations is Q1: paid donations per month × currency × channel.
	qMonthlyDonations = `
SELECT toStartOfMonth(paid_at) AS month,
       currency,
       channel,
       count()                  AS bonds,
       uniqExact(donor_id)      AS donors,
       sum(amount_minor)        AS amount_minor
FROM analytics.donation_bonds FINAL
WHERE association_id = {assoc:UInt64}
  AND paid_at != toDateTime64(0, 3, 'UTC')
  AND paid_at >= {from:DateTime64(3)}
  AND is_deleted = 0
GROUP BY month, currency, channel
ORDER BY month, currency, channel`

	// qCauseProgress is Q2: funds raised per cause in the window. Raised
	// volume combines direct bonds (donation_bonds.cause_id) with the
	// allocations of multi-line bonds (bond_items of bonds whose cause_id is 0).
	// countIf(r.cause_id != 0) skips LEFT JOIN default rows (ClickHouse fills
	// unmatched rows with zero rather than NULL).
	qCauseProgress = `
SELECT c.cause_id,
       c.title_ar,
       c.title_en,
       c.category,
       c.currency,
       c.target_amount_minor,
       c.has_target,
       coalesce(sum(r.amount_minor), 0) AS raised_minor,
       countIf(r.cause_id != 0)         AS donations,
       if(c.has_target = 1 AND c.target_amount_minor > 0,
          round(100.0 * coalesce(sum(r.amount_minor), 0) / c.target_amount_minor, 2),
          toFloat64(0))                 AS progress_pct
FROM (
    SELECT cause_id, title_ar, title_en, category, currency, target_amount_minor, has_target
    FROM analytics.dim_causes FINAL
    WHERE association_id = {assoc:UInt64}
      AND is_deleted = 0
) AS c
LEFT JOIN (
    SELECT cause_id, amount_minor
    FROM analytics.donation_bonds FINAL
    WHERE association_id = {assoc:UInt64}
      AND cause_id != 0
      AND paid_at != toDateTime64(0, 3, 'UTC')
      AND paid_at >= {from:DateTime64(3)} AND paid_at < {to:DateTime64(3)}
      AND is_deleted = 0
    UNION ALL
    SELECT i.cause_id AS cause_id, i.amount_minor AS amount_minor
    FROM analytics.bond_items AS i
    INNER JOIN (
        SELECT bond_id
        FROM analytics.donation_bonds FINAL
        WHERE association_id = {assoc:UInt64}
          AND cause_id = 0
          AND paid_at != toDateTime64(0, 3, 'UTC')
          AND paid_at >= {from:DateTime64(3)} AND paid_at < {to:DateTime64(3)}
          AND is_deleted = 0
    ) AS b ON b.bond_id = i.bond_id
    WHERE i.association_id = {assoc:UInt64}
      AND i.is_deleted = 0
) AS r ON r.cause_id = c.cause_id
GROUP BY c.cause_id, c.title_ar, c.title_en, c.category, c.currency,
         c.target_amount_minor, c.has_target
ORDER BY raised_minor DESC, c.cause_id
LIMIT {lim:UInt32}`

	// qCauseProgressByID is Q2 for a single cause over all time: the progress
	// bar on the cause page.
	qCauseProgressByID = `
SELECT c.cause_id,
       c.title_ar,
       c.title_en,
       c.category,
       c.currency,
       c.target_amount_minor,
       c.has_target,
       coalesce(sum(r.amount_minor), 0) AS raised_minor,
       countIf(r.cause_id != 0)         AS donations,
       if(c.has_target = 1 AND c.target_amount_minor > 0,
          round(100.0 * coalesce(sum(r.amount_minor), 0) / c.target_amount_minor, 2),
          toFloat64(0))                 AS progress_pct
FROM (
    SELECT cause_id, title_ar, title_en, category, currency, target_amount_minor, has_target
    FROM analytics.dim_causes FINAL
    WHERE association_id = {assoc:UInt64}
      AND cause_id = {cause:UInt64}
      AND is_deleted = 0
) AS c
LEFT JOIN (
    SELECT cause_id, amount_minor
    FROM analytics.donation_bonds FINAL
    WHERE association_id = {assoc:UInt64}
      AND cause_id = {cause:UInt64}
      AND paid_at != toDateTime64(0, 3, 'UTC')
      AND is_deleted = 0
    UNION ALL
    SELECT i.cause_id AS cause_id, i.amount_minor AS amount_minor
    FROM analytics.bond_items AS i
    INNER JOIN (
        SELECT bond_id
        FROM analytics.donation_bonds FINAL
        WHERE association_id = {assoc:UInt64}
          AND cause_id = 0
          AND paid_at != toDateTime64(0, 3, 'UTC')
          AND is_deleted = 0
    ) AS b ON b.bond_id = i.bond_id
    WHERE i.association_id = {assoc:UInt64}
      AND i.cause_id = {cause:UInt64}
      AND i.is_deleted = 0
) AS r ON r.cause_id = c.cause_id
GROUP BY c.cause_id, c.title_ar, c.title_en, c.category, c.currency,
         c.target_amount_minor, c.has_target`

	// qBondFunnel is Q3: issued → paid conversion and time-to-pay (seconds)
	// for bonds issued inside the window. A bond counts as paid once paid_at is
	// set, even if it was later refunded (refunds are reported by Q6).
	qBondFunnel = `
SELECT count()                                      AS issued,
       countIf(paid_at != toDateTime64(0, 3, 'UTC')) AS paid,
       countIf(status = 'cancelled')                AS cancelled,
       countIf(status = 'refunded')                 AS refunded,
       sum(amount_minor)                            AS issued_minor,
       sumIf(amount_minor, paid_at != toDateTime64(0, 3, 'UTC')) AS paid_minor,
       if(count() = 0, toFloat64(0),
          100.0 * countIf(paid_at != toDateTime64(0, 3, 'UTC')) / count()) AS paid_conversion_pct,
       if(countIf(paid_at != toDateTime64(0, 3, 'UTC')) = 0, toFloat64(0),
          avgIf(dateDiff('second', issued_at, paid_at),
                paid_at != toDateTime64(0, 3, 'UTC'))) AS avg_time_to_pay_sec,
       if(countIf(paid_at != toDateTime64(0, 3, 'UTC')) = 0, toFloat64(0),
          quantileIf(0.5)(dateDiff('second', issued_at, paid_at),
                          paid_at != toDateTime64(0, 3, 'UTC'))) AS p50_time_to_pay_sec,
       if(countIf(paid_at != toDateTime64(0, 3, 'UTC')) = 0, toFloat64(0),
          quantileIf(0.9)(dateDiff('second', issued_at, paid_at),
                          paid_at != toDateTime64(0, 3, 'UTC'))) AS p90_time_to_pay_sec
FROM analytics.donation_bonds FINAL
WHERE association_id = {assoc:UInt64}
  AND issued_at >= {from:DateTime64(3)} AND issued_at < {to:DateTime64(3)}
  AND is_deleted = 0`

	// qDonationStats is Q4: average paid donation and percentiles.
	qDonationStats = `
SELECT count()                                            AS donations,
       sum(amount_minor)                                  AS total_minor,
       if(count() = 0, toFloat64(0), avg(amount_minor))   AS avg_minor,
       if(count() = 0, toFloat64(0), quantile(0.5)(amount_minor))  AS p50_minor,
       if(count() = 0, toFloat64(0), quantile(0.9)(amount_minor))  AS p90_minor,
       if(count() = 0, toFloat64(0), quantile(0.99)(amount_minor)) AS p99_minor,
       min(amount_minor)                                  AS min_minor,
       max(amount_minor)                                  AS max_minor
FROM analytics.donation_bonds FINAL
WHERE association_id = {assoc:UInt64}
  AND paid_at != toDateTime64(0, 3, 'UTC')
  AND paid_at >= {from:DateTime64(3)} AND paid_at < {to:DateTime64(3)}
  AND is_deleted = 0`

	// qPaymentHealth is Q5: charge collection outcomes by method × provider ×
	// hour of day.
	qPaymentHealth = `
SELECT method,
       provider,
       toHour(created_at) AS hour,
       count()                                          AS attempts,
       countIf(status IN ('captured', 'succeeded'))     AS succeeded,
       countIf(status = 'failed')                       AS failed,
       if(count() = 0, toFloat64(0),
          100.0 * countIf(status IN ('captured', 'succeeded')) / count()) AS success_pct,
       sumIf(amount_minor, status IN ('captured', 'succeeded')) AS amount_minor
FROM analytics.payments FINAL
WHERE association_id = {assoc:UInt64}
  AND kind = 'charge'
  AND created_at >= {from:DateTime64(3)} AND created_at < {to:DateTime64(3)}
  AND is_deleted = 0
GROUP BY method, provider, hour
ORDER BY method, provider, hour`

	// qRefundRate is Q6: processed refunds requested in the window over
	// captured charge volume created in the window. The scalar aggregate
	// subqueries are CROSS JOINed so both sides always produce one row.
	qRefundRate = `
SELECT r.refunds,
       r.refunded_minor,
       r.pending_refunds,
       r.rejected_refunds,
       p.captured_count,
       p.captured_minor,
       if(p.captured_minor = 0, toFloat64(0),
          round(100.0 * r.refunded_minor / p.captured_minor, 2)) AS refund_rate_pct
FROM (
    SELECT countIf(status = 'processed')                    AS refunds,
           sumIf(amount_minor, status = 'processed')        AS refunded_minor,
           countIf(status IN ('requested', 'approved'))     AS pending_refunds,
           countIf(status = 'rejected')                     AS rejected_refunds
    FROM analytics.refunds FINAL
    WHERE association_id = {assoc:UInt64}
      AND requested_at >= {from:DateTime64(3)} AND requested_at < {to:DateTime64(3)}
      AND is_deleted = 0
) AS r
CROSS JOIN (
    SELECT countIf(status IN ('captured', 'succeeded'))     AS captured_count,
           sumIf(amount_minor, status IN ('captured', 'succeeded')) AS captured_minor
    FROM analytics.payments FINAL
    WHERE association_id = {assoc:UInt64}
      AND kind = 'charge'
      AND created_at >= {from:DateTime64(3)} AND created_at < {to:DateTime64(3)}
      AND is_deleted = 0
) AS p`

	// qDonorRetention is Q7: first-donation-month cohorts and retention by
	// month offset for the trailing window. donor_first is computed over all
	// time so a donor's cohort month is stable; cohorts and activity are
	// restricted to the window's first month onward.
	qDonorRetention = `
WITH donor_first AS (
    SELECT donor_id, min(toStartOfMonth(paid_at)) AS cohort_month
    FROM analytics.donation_bonds FINAL
    WHERE association_id = {assoc:UInt64}
      AND paid_at != toDateTime64(0, 3, 'UTC')
      AND is_deleted = 0
    GROUP BY donor_id
),
cohorts AS (
    SELECT cohort_month, uniqExact(donor_id) AS cohort_size
    FROM donor_first
    WHERE cohort_month >= toStartOfMonth({from:DateTime64(3)})
    GROUP BY cohort_month
),
activity AS (
    SELECT f.cohort_month AS cohort_month,
           toInt32(dateDiff('month', f.cohort_month, toStartOfMonth(b.paid_at))) AS month_offset,
           b.donor_id AS donor_id,
           b.amount_minor AS amount_minor
    FROM (
        SELECT donor_id, paid_at, amount_minor
        FROM analytics.donation_bonds FINAL
        WHERE association_id = {assoc:UInt64}
          AND paid_at != toDateTime64(0, 3, 'UTC')
          AND is_deleted = 0
          AND paid_at >= {from:DateTime64(3)} AND paid_at < {to:DateTime64(3)}
    ) AS b
    INNER JOIN donor_first AS f ON f.donor_id = b.donor_id
    WHERE f.cohort_month >= toStartOfMonth({from:DateTime64(3)})
)
SELECT a.cohort_month,
       a.month_offset,
       a.donors,
       a.amount_minor,
       c.cohort_size,
       if(c.cohort_size = 0, toFloat64(0),
          round(100.0 * a.donors / c.cohort_size, 2)) AS retention_pct
FROM (
    SELECT cohort_month,
           month_offset,
           uniqExact(donor_id) AS donors,
           sum(amount_minor)   AS amount_minor
    FROM activity
    GROUP BY cohort_month, month_offset
) AS a
INNER JOIN cohorts AS c ON c.cohort_month = a.cohort_month
ORDER BY a.cohort_month, a.month_offset`

	// qActiveDonors is Q8: distinct active donors and first-time donors per day.
	qActiveDonors = `
WITH first_day AS (
    SELECT donor_id, min(toDate(paid_at)) AS first_day
    FROM analytics.donation_bonds FINAL
    WHERE association_id = {assoc:UInt64}
      AND paid_at != toDateTime64(0, 3, 'UTC')
      AND is_deleted = 0
    GROUP BY donor_id
)
SELECT toDate(b.paid_at) AS day,
       uniqExact(b.donor_id)                              AS active_donors,
       uniqExactIf(b.donor_id, toDate(b.paid_at) = f.first_day) AS new_donors
FROM (
    SELECT donor_id, paid_at
    FROM analytics.donation_bonds FINAL
    WHERE association_id = {assoc:UInt64}
      AND paid_at != toDateTime64(0, 3, 'UTC')
      AND is_deleted = 0
      AND paid_at >= {from:DateTime64(3)} AND paid_at < {to:DateTime64(3)}
) AS b
INNER JOIN first_day AS f ON f.donor_id = b.donor_id
GROUP BY day
ORDER BY day`

	// qMarketerPerformance is Q9: attributed donations and accrued vs settled
	// commissions per marketer, for entries accrued in the window. The
	// marketer name comes from the dimension, allowing platform marketers
	// (association_id = 0).
	qMarketerPerformance = `
SELECT e.marketer_id,
       coalesce(m.full_name, '') AS marketer_name,
       uniqExact(e.bond_id)      AS bonds,
       sumIf(e.base_amount_minor, e.status != 'cancelled') AS donation_minor,
       sumIf(e.amount_minor, e.status = 'accrued')          AS accrued_minor,
       sumIf(e.amount_minor, e.status = 'settled')          AS settled_minor,
       sumIf(e.amount_minor, e.status = 'cancelled')        AS cancelled_minor,
       sumIf(e.amount_minor, e.status = 'accrued')          AS outstanding_minor,
       count()                                              AS entries
FROM (
    SELECT marketer_id, bond_id, base_amount_minor, amount_minor, status
    FROM analytics.commission_entries FINAL
    WHERE association_id = {assoc:UInt64}
      AND accrued_at >= {from:DateTime64(3)} AND accrued_at < {to:DateTime64(3)}
      AND is_deleted = 0
) AS e
LEFT JOIN (
    SELECT marketer_id, full_name
    FROM analytics.dim_marketers FINAL
    WHERE is_deleted = 0
      AND (association_id = {assoc:UInt64} OR association_id = 0)
) AS m ON m.marketer_id = e.marketer_id
GROUP BY e.marketer_id, m.full_name
ORDER BY accrued_minor DESC, e.marketer_id`

	// qAuditActivity is Q10: audit events per day × actor scope × action for an
	// association — its own activity plus platform operators acting on its
	// behalf. audit_logs is append-only and read without FINAL.
	qAuditActivity = `
SELECT toDate(created_at)  AS day,
       actor_scope,
       action,
       count()             AS events,
       uniqExact(actor_user_id) AS actors
FROM analytics.audit_logs
WHERE (association_id = {assoc:UInt64} OR on_behalf_of_association_id = {assoc:UInt64})
  AND created_at >= {from:DateTime64(3)} AND created_at < {to:DateTime64(3)}
  AND is_deleted = 0
GROUP BY day, actor_scope, action
ORDER BY day, events DESC, actor_scope, action`

	// qOperatorAccess is Q10 (platform view): actions performed by platform
	// operators inside associations, grouped per association × operator.
	qOperatorAccess = `
SELECT o.association_id,
       coalesce(a.name_ar, '') AS association_name,
       o.actor_user_id,
       o.actions,
       o.last_action_at
FROM (
    SELECT on_behalf_of_association_id AS association_id,
           actor_user_id,
           count()             AS actions,
           max(created_at)     AS last_action_at
    FROM analytics.audit_logs
    WHERE actor_scope = 'platform'
      AND on_behalf_of_association_id != 0
      AND created_at >= {from:DateTime64(3)} AND created_at < {to:DateTime64(3)}
      AND is_deleted = 0
    GROUP BY association_id, actor_user_id
) AS o
LEFT JOIN (
    SELECT association_id, name_ar
    FROM analytics.dim_associations FINAL
    WHERE is_deleted = 0
) AS a ON a.association_id = o.association_id
ORDER BY o.actions DESC, o.association_id, o.actor_user_id
LIMIT {lim:UInt32}`
)

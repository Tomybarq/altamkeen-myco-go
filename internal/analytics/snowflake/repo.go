// Package snowflake implements the columnar read model
// (contracts.AnalyticsRepository) against Snowflake over database/sql.
//
// It is the documented alternative for deployments that cannot self-host
// ClickHouse. The adapter is intentionally thin: it queries the mirror objects
// maintained by Snowpipe Streaming + Streams/Tasks with ANSI SQL and positional
// `?` placeholders, and reuses the shared row scanners from internal/analytics
// so DTO shaping stays identical to the ClickHouse adapter.
//
// Object mapping (ClickHouse → Snowflake):
//
//	analytics.dim_associations     → ANALYTICS.DIM_ASSOCIATIONS
//	analytics.dim_donors           → ANALYTICS.DIM_DONORS
//	analytics.dim_causes           → ANALYTICS.DIM_CAUSES
//	analytics.dim_marketers        → ANALYTICS.DIM_MARKETERS
//	analytics.donation_bonds       → ANALYTICS.DONATION_BONDS
//	analytics.bond_items           → ANALYTICS.BOND_ITEMS
//	analytics.payments             → ANALYTICS.PAYMENTS
//	analytics.refunds              → ANALYTICS.REFUNDS
//	analytics.commission_entries   → ANALYTICS.COMMISSION_ENTRIES
//	analytics.audit_logs           → ANALYTICS.AUDIT_LOGS
//	analytics.domain_events        → ANALYTICS.DOMAIN_EVENTS
//
// Streams/Tasks MERGE the ReplacingMergeTree history before readers see it, so
// there is no FINAL clause and deleted rows are filtered with IS_DELETED = 0.
// Unlike ClickHouse (zero-timestamp sentinel), the mirror keeps real NULLs, so
// a paid bond is `PAID_AT IS NOT NULL`.
package snowflake

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/analytics"
)

// DefaultTimeout bounds a single analytical query. Snowflake warehouses are
// billed per second, so the guardrail is tighter than on ClickHouse.
const DefaultTimeout = 10 * time.Second

var _ contracts.AnalyticsRepository = (*Repository)(nil)

// Querier is the subset of *sql.DB the adapter needs, which keeps the
// repository unit-testable with a fake.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Observer receives the duration of each catalog query.
type Observer func(query string, d time.Duration)

// Option customises a Repository.
type Option func(*Repository)

// WithObserver installs a query-duration observer.
func WithObserver(o Observer) Option {
	return func(r *Repository) { r.observer = o }
}

// WithTimeout overrides the per-query timeout.
func WithTimeout(d time.Duration) Option {
	return func(r *Repository) {
		if d > 0 {
			r.timeout = d
		}
	}
}

// Repository is the Snowflake-backed AnalyticsRepository.
type Repository struct {
	db       Querier
	timeout  time.Duration
	observer Observer
}

// New wraps a Snowflake *sql.DB (or any Querier).
func New(db Querier, opts ...Option) *Repository {
	r := &Repository{db: db, timeout: DefaultTimeout}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

func (r *Repository) begin(ctx context.Context, name string) (context.Context, func()) {
	qctx, cancel := context.WithTimeout(ctx, r.timeout)
	start := time.Now()
	return qctx, func() {
		if r.observer != nil {
			r.observer(name, time.Since(start))
		}
		cancel()
	}
}

// Query methods -------------------------------------------------------------

// DailyDonations is Q1.
func (r *Repository) DailyDonations(ctx context.Context, q contracts.RangeQuery) ([]contracts.DonationPoint, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, done := r.begin(ctx, "Q1_daily_donations")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT TO_DATE(PAID_AT) AS DAY, CURRENCY, CHANNEL,
       COUNT(*) AS BONDS,
       COUNT(DISTINCT DONOR_ID) AS DONORS,
       COALESCE(SUM(AMOUNT_MINOR), 0) AS AMOUNT_MINOR
FROM ANALYTICS.DONATION_BONDS
WHERE ASSOCIATION_ID = ? AND PAID_AT IS NOT NULL
  AND PAID_AT >= ? AND PAID_AT < ? AND IS_DELETED = 0
GROUP BY DAY, CURRENCY, CHANNEL
ORDER BY DAY, CURRENCY, CHANNEL`,
		q.AssociationID, q.From.UTC(), q.To.UTC())
	if err != nil {
		return nil, fmt.Errorf("snowflake: daily donations: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonationPoint)
	if err != nil {
		return nil, fmt.Errorf("snowflake: daily donations: %w", err)
	}
	return out, nil
}

// MonthlyDonations is Q1 over the trailing months (including the current).
func (r *Repository) MonthlyDonations(ctx context.Context, associationID uint64, months int) ([]contracts.DonationPoint, error) {
	if associationID == 0 {
		return nil, contracts.ErrAssociationRequired
	}
	from := monthsStart(clampMonths(months))
	qctx, done := r.begin(ctx, "Q1_monthly_donations")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT DATE_TRUNC('MONTH', PAID_AT) AS MONTH, CURRENCY, CHANNEL,
       COUNT(*) AS BONDS,
       COUNT(DISTINCT DONOR_ID) AS DONORS,
       COALESCE(SUM(AMOUNT_MINOR), 0) AS AMOUNT_MINOR
FROM ANALYTICS.DONATION_BONDS
WHERE ASSOCIATION_ID = ? AND PAID_AT IS NOT NULL
  AND PAID_AT >= ? AND IS_DELETED = 0
GROUP BY MONTH, CURRENCY, CHANNEL
ORDER BY MONTH, CURRENCY, CHANNEL`, associationID, from)
	if err != nil {
		return nil, fmt.Errorf("snowflake: monthly donations: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonationPoint)
	if err != nil {
		return nil, fmt.Errorf("snowflake: monthly donations: %w", err)
	}
	return out, nil
}

// CauseProgress is Q2.
func (r *Repository) CauseProgress(ctx context.Context, q contracts.RangeQuery, limit int) ([]contracts.CauseProgress, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	lim := clamp(limit, 1, 200)
	qctx, done := r.begin(ctx, "Q2_cause_progress")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT C.CAUSE_ID, C.TITLE_AR, C.TITLE_EN, C.CATEGORY, C.CURRENCY,
       C.TARGET_AMOUNT_MINOR,
       CASE WHEN C.HAS_TARGET = 1 THEN 1 ELSE 0 END AS HAS_TARGET,
       COALESCE(SUM(R.AMOUNT_MINOR), 0) AS RAISED_MINOR,
       COUNT(R.CAUSE_ID) AS DONATIONS,
       CAST(CASE WHEN C.HAS_TARGET = 1 AND C.TARGET_AMOUNT_MINOR > 0
                 THEN ROUND(100.0 * COALESCE(SUM(R.AMOUNT_MINOR), 0) / C.TARGET_AMOUNT_MINOR, 2)
                 ELSE 0 END AS FLOAT) AS PROGRESS_PCT
FROM (
    SELECT CAUSE_ID, TITLE_AR, TITLE_EN, CATEGORY, CURRENCY, TARGET_AMOUNT_MINOR, HAS_TARGET
    FROM ANALYTICS.DIM_CAUSES
    WHERE ASSOCIATION_ID = ? AND IS_DELETED = 0
) AS C
LEFT JOIN (
    SELECT CAUSE_ID, AMOUNT_MINOR
    FROM ANALYTICS.DONATION_BONDS
    WHERE ASSOCIATION_ID = ? AND CAUSE_ID <> 0
      AND PAID_AT IS NOT NULL AND PAID_AT >= ? AND PAID_AT < ? AND IS_DELETED = 0
    UNION ALL
    SELECT I.CAUSE_ID AS CAUSE_ID, I.AMOUNT_MINOR AS AMOUNT_MINOR
    FROM ANALYTICS.BOND_ITEMS AS I
    INNER JOIN (
        SELECT BOND_ID
        FROM ANALYTICS.DONATION_BONDS
        WHERE ASSOCIATION_ID = ? AND CAUSE_ID = 0
          AND PAID_AT IS NOT NULL AND PAID_AT >= ? AND PAID_AT < ? AND IS_DELETED = 0
    ) AS B ON B.BOND_ID = I.BOND_ID
    WHERE I.ASSOCIATION_ID = ? AND I.IS_DELETED = 0
) AS R ON R.CAUSE_ID = C.CAUSE_ID
GROUP BY C.CAUSE_ID, C.TITLE_AR, C.TITLE_EN, C.CATEGORY, C.CURRENCY,
         C.TARGET_AMOUNT_MINOR, C.HAS_TARGET
ORDER BY RAISED_MINOR DESC, C.CAUSE_ID
LIMIT ?`,
		q.AssociationID,                           // C
		q.AssociationID, q.From.UTC(), q.To.UTC(), // R: direct bonds
		q.AssociationID, q.From.UTC(), q.To.UTC(), // B: multi-line bonds
		q.AssociationID, // I: bond_items
		lim)
	if err != nil {
		return nil, fmt.Errorf("snowflake: cause progress: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanCauseProgress)
	if err != nil {
		return nil, fmt.Errorf("snowflake: cause progress: %w", err)
	}
	return out, nil
}

// CauseProgressByID is Q2 for a single cause over all time.
func (r *Repository) CauseProgressByID(ctx context.Context, associationID, causeID uint64) (contracts.CauseProgress, error) {
	if associationID == 0 {
		return contracts.CauseProgress{}, contracts.ErrAssociationRequired
	}
	if causeID == 0 {
		return contracts.CauseProgress{}, contracts.ErrCauseRequired
	}
	qctx, done := r.begin(ctx, "Q2_cause_progress_by_id")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT C.CAUSE_ID, C.TITLE_AR, C.TITLE_EN, C.CATEGORY, C.CURRENCY,
       C.TARGET_AMOUNT_MINOR,
       CASE WHEN C.HAS_TARGET = 1 THEN 1 ELSE 0 END AS HAS_TARGET,
       COALESCE(SUM(R.AMOUNT_MINOR), 0) AS RAISED_MINOR,
       COUNT(R.CAUSE_ID) AS DONATIONS,
       CAST(CASE WHEN C.HAS_TARGET = 1 AND C.TARGET_AMOUNT_MINOR > 0
                 THEN ROUND(100.0 * COALESCE(SUM(R.AMOUNT_MINOR), 0) / C.TARGET_AMOUNT_MINOR, 2)
                 ELSE 0 END AS FLOAT) AS PROGRESS_PCT
FROM (
    SELECT CAUSE_ID, TITLE_AR, TITLE_EN, CATEGORY, CURRENCY, TARGET_AMOUNT_MINOR, HAS_TARGET
    FROM ANALYTICS.DIM_CAUSES
    WHERE ASSOCIATION_ID = ? AND CAUSE_ID = ? AND IS_DELETED = 0
) AS C
LEFT JOIN (
    SELECT CAUSE_ID, AMOUNT_MINOR
    FROM ANALYTICS.DONATION_BONDS
    WHERE ASSOCIATION_ID = ? AND CAUSE_ID = ? AND PAID_AT IS NOT NULL AND IS_DELETED = 0
    UNION ALL
    SELECT I.CAUSE_ID AS CAUSE_ID, I.AMOUNT_MINOR AS AMOUNT_MINOR
    FROM ANALYTICS.BOND_ITEMS AS I
    INNER JOIN (
        SELECT BOND_ID
        FROM ANALYTICS.DONATION_BONDS
        WHERE ASSOCIATION_ID = ? AND CAUSE_ID = 0 AND PAID_AT IS NOT NULL AND IS_DELETED = 0
    ) AS B ON B.BOND_ID = I.BOND_ID
    WHERE I.ASSOCIATION_ID = ? AND I.CAUSE_ID = ? AND I.IS_DELETED = 0
) AS R ON R.CAUSE_ID = C.CAUSE_ID
GROUP BY C.CAUSE_ID, C.TITLE_AR, C.TITLE_EN, C.CATEGORY, C.CURRENCY,
         C.TARGET_AMOUNT_MINOR, C.HAS_TARGET`,
		associationID, causeID, // C
		associationID, causeID, // R: direct bonds
		associationID,          // B: multi-line bonds
		associationID, causeID) // I: bond_items
	if err != nil {
		return contracts.CauseProgress{}, fmt.Errorf("snowflake: cause progress by id: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanCauseProgress)
	if err != nil {
		return contracts.CauseProgress{}, fmt.Errorf("snowflake: cause progress by id: %w", err)
	}
	if len(out) == 0 {
		return contracts.CauseProgress{}, nil
	}
	return out[0], nil
}

// BondFunnel is Q3.
func (r *Repository) BondFunnel(ctx context.Context, q contracts.RangeQuery) (contracts.BondFunnel, error) {
	if err := q.Validate(); err != nil {
		return contracts.BondFunnel{}, err
	}
	qctx, done := r.begin(ctx, "Q3_bond_funnel")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT COUNT(*) AS ISSUED,
       COUNT_IF(PAID_AT IS NOT NULL) AS PAID,
       COUNT_IF(STATUS = 'cancelled') AS CANCELLED,
       COUNT_IF(STATUS = 'refunded') AS REFUNDED,
       COALESCE(SUM(AMOUNT_MINOR), 0) AS ISSUED_MINOR,
       COALESCE(SUM(IFF(PAID_AT IS NOT NULL, AMOUNT_MINOR, 0)), 0) AS PAID_MINOR,
       CAST(DIV0(100.0 * COUNT_IF(PAID_AT IS NOT NULL), COUNT(*)) AS FLOAT) AS PAID_CONVERSION_PCT,
       CAST(COALESCE(AVG(IFF(PAID_AT IS NOT NULL, DATEDIFF('second', ISSUED_AT, PAID_AT), NULL)), 0) AS FLOAT) AS AVG_TIME_TO_PAY_SEC,
       CAST(COALESCE(APPROX_PERCENTILE(IFF(PAID_AT IS NOT NULL, DATEDIFF('second', ISSUED_AT, PAID_AT), NULL), 0.5), 0) AS FLOAT) AS P50_TIME_TO_PAY_SEC,
       CAST(COALESCE(APPROX_PERCENTILE(IFF(PAID_AT IS NOT NULL, DATEDIFF('second', ISSUED_AT, PAID_AT), NULL), 0.9), 0) AS FLOAT) AS P90_TIME_TO_PAY_SEC
FROM ANALYTICS.DONATION_BONDS
WHERE ASSOCIATION_ID = ? AND ISSUED_AT >= ? AND ISSUED_AT < ? AND IS_DELETED = 0`,
		q.AssociationID, q.From.UTC(), q.To.UTC())
	if err != nil {
		return contracts.BondFunnel{}, fmt.Errorf("snowflake: bond funnel: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanBondFunnel)
	if err != nil {
		return contracts.BondFunnel{}, fmt.Errorf("snowflake: bond funnel: %w", err)
	}
	if len(out) == 0 {
		return contracts.BondFunnel{}, nil
	}
	return out[0], nil
}

// DonationStats is Q4.
func (r *Repository) DonationStats(ctx context.Context, q contracts.RangeQuery) (contracts.DonationStats, error) {
	if err := q.Validate(); err != nil {
		return contracts.DonationStats{}, err
	}
	qctx, done := r.begin(ctx, "Q4_donation_stats")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT COUNT(*) AS DONATIONS,
       COALESCE(SUM(AMOUNT_MINOR), 0) AS TOTAL_MINOR,
       CAST(COALESCE(AVG(AMOUNT_MINOR), 0) AS FLOAT) AS AVG_MINOR,
       CAST(COALESCE(APPROX_PERCENTILE(AMOUNT_MINOR, 0.5), 0) AS FLOAT) AS P50_MINOR,
       CAST(COALESCE(APPROX_PERCENTILE(AMOUNT_MINOR, 0.9), 0) AS FLOAT) AS P90_MINOR,
       CAST(COALESCE(APPROX_PERCENTILE(AMOUNT_MINOR, 0.99), 0) AS FLOAT) AS P99_MINOR,
       COALESCE(MIN(AMOUNT_MINOR), 0) AS MIN_MINOR,
       COALESCE(MAX(AMOUNT_MINOR), 0) AS MAX_MINOR
FROM ANALYTICS.DONATION_BONDS
WHERE ASSOCIATION_ID = ? AND PAID_AT IS NOT NULL
  AND PAID_AT >= ? AND PAID_AT < ? AND IS_DELETED = 0`,
		q.AssociationID, q.From.UTC(), q.To.UTC())
	if err != nil {
		return contracts.DonationStats{}, fmt.Errorf("snowflake: donation stats: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonationStats)
	if err != nil {
		return contracts.DonationStats{}, fmt.Errorf("snowflake: donation stats: %w", err)
	}
	if len(out) == 0 {
		return contracts.DonationStats{}, nil
	}
	return out[0], nil
}

// PaymentHealth is Q5. The HOUR alias gets a trailing underscore to avoid
// colliding with the HOUR() function name.
func (r *Repository) PaymentHealth(ctx context.Context, q contracts.RangeQuery) ([]contracts.PaymentHealthRow, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, done := r.begin(ctx, "Q5_payment_health")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT METHOD, PROVIDER, HOUR(CREATED_AT) AS HOUR_,
       COUNT(*) AS ATTEMPTS,
       COUNT_IF(STATUS IN ('captured', 'succeeded')) AS SUCCEEDED,
       COUNT_IF(STATUS = 'failed') AS FAILED,
       CAST(DIV0(100.0 * COUNT_IF(STATUS IN ('captured', 'succeeded')), COUNT(*)) AS FLOAT) AS SUCCESS_PCT,
       COALESCE(SUM(IFF(STATUS IN ('captured', 'succeeded'), AMOUNT_MINOR, 0)), 0) AS AMOUNT_MINOR
FROM ANALYTICS.PAYMENTS
WHERE ASSOCIATION_ID = ? AND KIND = 'charge'
  AND CREATED_AT >= ? AND CREATED_AT < ? AND IS_DELETED = 0
GROUP BY METHOD, PROVIDER, HOUR_
ORDER BY METHOD, PROVIDER, HOUR_`,
		q.AssociationID, q.From.UTC(), q.To.UTC())
	if err != nil {
		return nil, fmt.Errorf("snowflake: payment health: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanPaymentHealthRow)
	if err != nil {
		return nil, fmt.Errorf("snowflake: payment health: %w", err)
	}
	return out, nil
}

// RefundRate is Q6.
func (r *Repository) RefundRate(ctx context.Context, q contracts.RangeQuery) (contracts.RefundSummary, error) {
	if err := q.Validate(); err != nil {
		return contracts.RefundSummary{}, err
	}
	qctx, done := r.begin(ctx, "Q6_refund_rate")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT R.REFUNDS, R.REFUNDED_MINOR, R.PENDING_REFUNDS, R.REJECTED_REFUNDS,
       P.CAPTURED_COUNT, P.CAPTURED_MINOR,
       CAST(CASE WHEN P.CAPTURED_MINOR = 0 THEN 0
                 ELSE ROUND(100.0 * R.REFUNDED_MINOR / P.CAPTURED_MINOR, 2) END AS FLOAT) AS REFUND_RATE_PCT
FROM (
    SELECT COUNT_IF(STATUS = 'processed') AS REFUNDS,
           COALESCE(SUM(IFF(STATUS = 'processed', AMOUNT_MINOR, 0)), 0) AS REFUNDED_MINOR,
           COUNT_IF(STATUS IN ('requested', 'approved')) AS PENDING_REFUNDS,
           COUNT_IF(STATUS = 'rejected') AS REJECTED_REFUNDS
    FROM ANALYTICS.REFUNDS
    WHERE ASSOCIATION_ID = ? AND REQUESTED_AT >= ? AND REQUESTED_AT < ? AND IS_DELETED = 0
) AS R
CROSS JOIN (
    SELECT COUNT_IF(STATUS IN ('captured', 'succeeded')) AS CAPTURED_COUNT,
           COALESCE(SUM(IFF(STATUS IN ('captured', 'succeeded'), AMOUNT_MINOR, 0)), 0) AS CAPTURED_MINOR
    FROM ANALYTICS.PAYMENTS
    WHERE ASSOCIATION_ID = ? AND KIND = 'charge'
      AND CREATED_AT >= ? AND CREATED_AT < ? AND IS_DELETED = 0
) AS P`,
		q.AssociationID, q.From.UTC(), q.To.UTC(),
		q.AssociationID, q.From.UTC(), q.To.UTC())
	if err != nil {
		return contracts.RefundSummary{}, fmt.Errorf("snowflake: refund rate: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanRefundSummary)
	if err != nil {
		return contracts.RefundSummary{}, fmt.Errorf("snowflake: refund rate: %w", err)
	}
	if len(out) == 0 {
		return contracts.RefundSummary{}, nil
	}
	return out[0], nil
}

// DonorRetention is Q7.
func (r *Repository) DonorRetention(ctx context.Context, associationID uint64, months int) ([]contracts.DonorCohort, error) {
	if associationID == 0 {
		return nil, contracts.ErrAssociationRequired
	}
	from := monthsStart(clampMonths(months))
	to := monthsEnd()
	qctx, done := r.begin(ctx, "Q7_donor_retention")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
WITH DONOR_FIRST AS (
    SELECT DONOR_ID, MIN(DATE_TRUNC('MONTH', PAID_AT)) AS COHORT_MONTH
    FROM ANALYTICS.DONATION_BONDS
    WHERE ASSOCIATION_ID = ? AND PAID_AT IS NOT NULL AND IS_DELETED = 0
    GROUP BY DONOR_ID
),
COHORTS AS (
    SELECT COHORT_MONTH, COUNT(DISTINCT DONOR_ID) AS COHORT_SIZE
    FROM DONOR_FIRST
    WHERE COHORT_MONTH >= DATE_TRUNC('MONTH', ?::TIMESTAMP)
    GROUP BY COHORT_MONTH
),
ACTIVITY AS (
    SELECT F.COHORT_MONTH AS COHORT_MONTH,
           DATEDIFF('month', F.COHORT_MONTH, DATE_TRUNC('MONTH', B.PAID_AT)) AS MONTH_OFFSET,
           B.DONOR_ID AS DONOR_ID,
           B.AMOUNT_MINOR AS AMOUNT_MINOR
    FROM ANALYTICS.DONATION_BONDS AS B
    INNER JOIN DONOR_FIRST AS F ON F.DONOR_ID = B.DONOR_ID
    WHERE B.ASSOCIATION_ID = ? AND B.PAID_AT IS NOT NULL AND B.IS_DELETED = 0
      AND B.PAID_AT >= ? AND B.PAID_AT < ?
      AND F.COHORT_MONTH >= DATE_TRUNC('MONTH', ?::TIMESTAMP)
)
SELECT A.COHORT_MONTH, A.MONTH_OFFSET, A.DONORS, A.AMOUNT_MINOR, C.COHORT_SIZE,
       CAST(CASE WHEN C.COHORT_SIZE = 0 THEN 0
                 ELSE ROUND(100.0 * A.DONORS / C.COHORT_SIZE, 2) END AS FLOAT) AS RETENTION_PCT
FROM (
    SELECT COHORT_MONTH, MONTH_OFFSET,
           COUNT(DISTINCT DONOR_ID) AS DONORS,
           COALESCE(SUM(AMOUNT_MINOR), 0) AS AMOUNT_MINOR
    FROM ACTIVITY
    GROUP BY COHORT_MONTH, MONTH_OFFSET
) AS A
INNER JOIN COHORTS AS C ON C.COHORT_MONTH = A.COHORT_MONTH
ORDER BY A.COHORT_MONTH, A.MONTH_OFFSET`,
		associationID,           // DONOR_FIRST
		from,                    // COHORTS
		associationID, from, to, // ACTIVITY: bonds
		from) // ACTIVITY: cohort floor
	if err != nil {
		return nil, fmt.Errorf("snowflake: donor retention: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonorCohort)
	if err != nil {
		return nil, fmt.Errorf("snowflake: donor retention: %w", err)
	}
	return out, nil
}

// ActiveDonors is Q8.
func (r *Repository) ActiveDonors(ctx context.Context, q contracts.RangeQuery) ([]contracts.ActiveDonorPoint, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, done := r.begin(ctx, "Q8_active_donors")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
WITH FIRST_DAY AS (
    SELECT DONOR_ID, MIN(TO_DATE(PAID_AT)) AS FIRST_DAY
    FROM ANALYTICS.DONATION_BONDS
    WHERE ASSOCIATION_ID = ? AND PAID_AT IS NOT NULL AND IS_DELETED = 0
    GROUP BY DONOR_ID
)
SELECT TO_DATE(B.PAID_AT) AS DAY,
       COUNT(DISTINCT B.DONOR_ID) AS ACTIVE_DONORS,
       COUNT(DISTINCT CASE WHEN TO_DATE(B.PAID_AT) = F.FIRST_DAY THEN B.DONOR_ID END) AS NEW_DONORS
FROM ANALYTICS.DONATION_BONDS AS B
INNER JOIN FIRST_DAY AS F ON F.DONOR_ID = B.DONOR_ID
WHERE B.ASSOCIATION_ID = ? AND B.PAID_AT IS NOT NULL
  AND B.PAID_AT >= ? AND B.PAID_AT < ? AND B.IS_DELETED = 0
GROUP BY DAY
ORDER BY DAY`,
		q.AssociationID, q.AssociationID, q.From.UTC(), q.To.UTC())
	if err != nil {
		return nil, fmt.Errorf("snowflake: active donors: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanActiveDonorPoint)
	if err != nil {
		return nil, fmt.Errorf("snowflake: active donors: %w", err)
	}
	return out, nil
}

// MarketerPerformance is Q9.
func (r *Repository) MarketerPerformance(ctx context.Context, q contracts.RangeQuery) ([]contracts.MarketerPerformance, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, done := r.begin(ctx, "Q9_marketer_performance")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT E.MARKETER_ID,
       COALESCE(M.FULL_NAME, '') AS MARKETER_NAME,
       COUNT(DISTINCT E.BOND_ID) AS BONDS,
       COALESCE(SUM(IFF(E.STATUS <> 'cancelled', E.BASE_AMOUNT_MINOR, 0)), 0) AS DONATION_MINOR,
       COALESCE(SUM(IFF(E.STATUS = 'accrued', E.AMOUNT_MINOR, 0)), 0) AS ACCRUED_MINOR,
       COALESCE(SUM(IFF(E.STATUS = 'settled', E.AMOUNT_MINOR, 0)), 0) AS SETTLED_MINOR,
       COALESCE(SUM(IFF(E.STATUS = 'cancelled', E.AMOUNT_MINOR, 0)), 0) AS CANCELLED_MINOR,
       COALESCE(SUM(IFF(E.STATUS = 'accrued', E.AMOUNT_MINOR, 0)), 0) AS OUTSTANDING_MINOR,
       COUNT(*) AS ENTRIES
FROM ANALYTICS.COMMISSION_ENTRIES AS E
LEFT JOIN (
    SELECT MARKETER_ID, FULL_NAME
    FROM ANALYTICS.DIM_MARKETERS
    WHERE IS_DELETED = 0 AND (ASSOCIATION_ID = ? OR ASSOCIATION_ID = 0)
) AS M ON M.MARKETER_ID = E.MARKETER_ID
WHERE E.ASSOCIATION_ID = ? AND E.ACCRUED_AT >= ? AND E.ACCRUED_AT < ? AND E.IS_DELETED = 0
GROUP BY E.MARKETER_ID, M.FULL_NAME
ORDER BY ACCRUED_MINOR DESC, E.MARKETER_ID`,
		q.AssociationID,                           // M
		q.AssociationID, q.From.UTC(), q.To.UTC()) // E
	if err != nil {
		return nil, fmt.Errorf("snowflake: marketer performance: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanMarketerPerformance)
	if err != nil {
		return nil, fmt.Errorf("snowflake: marketer performance: %w", err)
	}
	return out, nil
}

// AuditActivity is Q10.
func (r *Repository) AuditActivity(ctx context.Context, q contracts.RangeQuery) ([]contracts.AuditActivityRow, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, done := r.begin(ctx, "Q10_audit_activity")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT TO_DATE(CREATED_AT) AS DAY, ACTOR_SCOPE, ACTION,
       COUNT(*) AS EVENTS,
       COUNT(DISTINCT ACTOR_USER_ID) AS ACTORS
FROM ANALYTICS.AUDIT_LOGS
WHERE (ASSOCIATION_ID = ? OR ON_BEHALF_OF_ASSOCIATION_ID = ?)
  AND CREATED_AT >= ? AND CREATED_AT < ? AND IS_DELETED = 0
GROUP BY DAY, ACTOR_SCOPE, ACTION
ORDER BY DAY, EVENTS DESC, ACTOR_SCOPE, ACTION`,
		q.AssociationID, q.AssociationID, q.From.UTC(), q.To.UTC())
	if err != nil {
		return nil, fmt.Errorf("snowflake: audit activity: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanAuditActivityRow)
	if err != nil {
		return nil, fmt.Errorf("snowflake: audit activity: %w", err)
	}
	return out, nil
}

// OperatorAccess is Q10 for the platform view.
func (r *Repository) OperatorAccess(ctx context.Context, from, to time.Time, limit int) ([]contracts.OperatorAccessRow, error) {
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return nil, contracts.ErrInvalidRange
	}
	lim := clamp(limit, 1, 200)
	qctx, done := r.begin(ctx, "Q10_operator_access")
	defer done()
	rows, err := r.db.QueryContext(qctx, `
SELECT O.ASSOCIATION_ID, COALESCE(A.NAME_AR, '') AS ASSOCIATION_NAME,
       O.ACTOR_USER_ID, O.ACTIONS, O.LAST_ACTION_AT
FROM (
    SELECT ON_BEHALF_OF_ASSOCIATION_ID AS ASSOCIATION_ID,
           ACTOR_USER_ID AS ACTOR_USER_ID,
           COUNT(*) AS ACTIONS,
           MAX(CREATED_AT) AS LAST_ACTION_AT
    FROM ANALYTICS.AUDIT_LOGS
    WHERE ACTOR_SCOPE = 'platform' AND ON_BEHALF_OF_ASSOCIATION_ID <> 0
      AND CREATED_AT >= ? AND CREATED_AT < ? AND IS_DELETED = 0
    GROUP BY ASSOCIATION_ID, ACTOR_USER_ID
) AS O
LEFT JOIN (
    SELECT ASSOCIATION_ID, NAME_AR
    FROM ANALYTICS.DIM_ASSOCIATIONS
    WHERE IS_DELETED = 0
) AS A ON A.ASSOCIATION_ID = O.ASSOCIATION_ID
ORDER BY O.ACTIONS DESC, O.ASSOCIATION_ID, O.ACTOR_USER_ID
LIMIT ?`,
		from.UTC(), to.UTC(), lim)
	if err != nil {
		return nil, fmt.Errorf("snowflake: operator access: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanOperatorAccessRow)
	if err != nil {
		return nil, fmt.Errorf("snowflake: operator access: %w", err)
	}
	return out, nil
}

// Helpers -------------------------------------------------------------------

// clampMonths bounds a trailing-month window into [1, 36].
func clampMonths(months int) int {
	if months <= 0 {
		return 12
	}
	if months > 36 {
		return 36
	}
	return months
}

// monthsStart returns the first instant (UTC) of the month months-1 months ago.
func monthsStart(months int) time.Time {
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, -(months - 1), 0)
}

// monthsEnd returns the first instant (UTC) of the next month.
func monthsEnd() time.Time {
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 1, 0)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

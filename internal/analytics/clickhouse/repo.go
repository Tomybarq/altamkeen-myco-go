// Package clickhouse implements the columnar read model
// (contracts.AnalyticsRepository) on top of ClickHouse using the native
// protocol driver (clickhouse-go v2).
//
// Every method:
//   - validates tenant scoping and the time range before touching the network
//     (contracts.ErrAssociationRequired for a zero association);
//   - runs under a per-query timeout (default 5s);
//   - binds all values as server-side query parameters ({name:Type});
//   - reports its duration to the optional Observer so the application can
//     expose myco_analytics_query_duration_seconds{query}.
package clickhouse

import (
	"context"
	"fmt"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/analytics"
)

// DefaultTimeout bounds a single analytical query.
const DefaultTimeout = 5 * time.Second

// Compile-time proof that the adapter satisfies the contract.
var _ contracts.AnalyticsRepository = (*Repository)(nil)

// Observer receives the duration of each catalog query, keyed by its stable
// name (for example "Q1_daily_donations"). The application wires it to a
// Prometheus histogram.
type Observer func(query string, d time.Duration)

// Option customises a Repository.
type Option func(*Repository)

// WithObserver installs a query-duration observer.
func WithObserver(o Observer) Option {
	return func(r *Repository) { r.observer = o }
}

// WithTimeout overrides the per-query timeout. Non-positive values are ignored.
func WithTimeout(d time.Duration) Option {
	return func(r *Repository) {
		if d > 0 {
			r.timeout = d
		}
	}
}

// DefaultMaxThreads caps per-query parallelism. Dashboard queries read a few
// thousand rollup rows; at concurrency 8 the server default (one thread per
// core) oversubscribes the CPU and doubles p95 (ADR-0004).
const DefaultMaxThreads = 2

// WithMaxThreads overrides the per-query max_threads (0 = server default).
func WithMaxThreads(n int) Option {
	return func(r *Repository) {
		if n >= 0 {
			r.maxThreads = n
		}
	}
}

// Repository is the ClickHouse-backed AnalyticsRepository.
type Repository struct {
	conn       driver.Conn
	timeout    time.Duration
	observer   Observer
	maxThreads int
	settings   ch.Settings
}

// New wraps an open driver connection. The caller owns the connection
// lifecycle (Close).
func New(conn driver.Conn, opts ...Option) *Repository {
	r := &Repository{conn: conn, timeout: DefaultTimeout, maxThreads: DefaultMaxThreads}
	for _, opt := range opts {
		opt(r)
	}
	r.settings = ch.Settings{"do_not_merge_across_partitions_select_final": 1}
	if r.maxThreads > 0 {
		r.settings["max_threads"] = r.maxThreads
	}
	return r
}

// Ping verifies connectivity to ClickHouse.
func (r *Repository) Ping(ctx context.Context) error {
	if err := r.conn.Ping(ctx); err != nil {
		return fmt.Errorf("clickhouse: ping: %w", err)
	}
	return nil
}

// Close releases the underlying connection.
func (r *Repository) Close() error {
	if r.conn == nil {
		return nil
	}
	return r.conn.Close()
}

func (r *Repository) observe(name string, start time.Time) {
	if r.observer != nil {
		r.observer(name, time.Since(start))
	}
}

// begin derives the per-query context and returns the deferred observer hook.
func (r *Repository) begin(ctx context.Context, name string) (context.Context, context.CancelFunc, func()) {
	qctx, cancel := context.WithTimeout(ctx, r.timeout)
	// Every query carries the repository settings: max_threads, and
	// do_not_merge_across_partitions_select_final so FINAL merges each
	// partition independently and the partition key still prunes (a no-op for
	// queries without FINAL).
	qctx = ch.Context(qctx, ch.WithSettings(r.settings))
	start := time.Now()
	return qctx, cancel, func() {
		r.observe(name, start)
		cancel()
	}
}

// Query methods -------------------------------------------------------------

// DailyDonations is Q1.
func (r *Repository) DailyDonations(ctx context.Context, q contracts.RangeQuery) ([]contracts.DonationPoint, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, _, done := r.begin(ctx, "Q1_daily_donations")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qDailyDonations,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: daily donations: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonationPoint)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: daily donations: %w", err)
	}
	return out, nil
}

// MonthlyDonations is Q1 over the trailing months (including the current).
func (r *Repository) MonthlyDonations(ctx context.Context, associationID uint64, months int) ([]contracts.DonationPoint, error) {
	if associationID == 0 {
		return nil, contracts.ErrAssociationRequired
	}
	from := monthsStart(clampMonths(months))
	qctx, _, done := r.begin(ctx, "Q1_monthly_donations")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qMonthlyDonations,
		ch.Named("assoc", associationID),
		namedTimestamp("from", from),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: monthly donations: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonationPoint)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: monthly donations: %w", err)
	}
	return out, nil
}

// CauseProgress is Q2.
func (r *Repository) CauseProgress(ctx context.Context, q contracts.RangeQuery, limit int) ([]contracts.CauseProgress, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, _, done := r.begin(ctx, "Q2_cause_progress")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qCauseProgress,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
		ch.Named("lim", clampLimit(limit)),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: cause progress: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanCauseProgress)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: cause progress: %w", err)
	}
	return out, nil
}

// CauseProgressByID is Q2 for a single cause over all time. A cause absent
// from the dimension yields a zero value with a nil error.
func (r *Repository) CauseProgressByID(ctx context.Context, associationID, causeID uint64) (contracts.CauseProgress, error) {
	if associationID == 0 {
		return contracts.CauseProgress{}, contracts.ErrAssociationRequired
	}
	if causeID == 0 {
		return contracts.CauseProgress{}, contracts.ErrCauseRequired
	}
	qctx, _, done := r.begin(ctx, "Q2_cause_progress_by_id")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qCauseProgressByID,
		ch.Named("assoc", associationID),
		ch.Named("cause", causeID),
	)
	if err != nil {
		return contracts.CauseProgress{}, fmt.Errorf("clickhouse: cause progress by id: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanCauseProgress)
	if err != nil {
		return contracts.CauseProgress{}, fmt.Errorf("clickhouse: cause progress by id: %w", err)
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
	qctx, _, done := r.begin(ctx, "Q3_bond_funnel")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qBondFunnel,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return contracts.BondFunnel{}, fmt.Errorf("clickhouse: bond funnel: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanBondFunnel)
	if err != nil {
		return contracts.BondFunnel{}, fmt.Errorf("clickhouse: bond funnel: %w", err)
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
	qctx, _, done := r.begin(ctx, "Q4_donation_stats")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qDonationStats,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return contracts.DonationStats{}, fmt.Errorf("clickhouse: donation stats: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonationStats)
	if err != nil {
		return contracts.DonationStats{}, fmt.Errorf("clickhouse: donation stats: %w", err)
	}
	if len(out) == 0 {
		return contracts.DonationStats{}, nil
	}
	return out[0], nil
}

// PaymentHealth is Q5.
func (r *Repository) PaymentHealth(ctx context.Context, q contracts.RangeQuery) ([]contracts.PaymentHealthRow, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, _, done := r.begin(ctx, "Q5_payment_health")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qPaymentHealth,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: payment health: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanPaymentHealthRow)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: payment health: %w", err)
	}
	return out, nil
}

// RefundRate is Q6.
func (r *Repository) RefundRate(ctx context.Context, q contracts.RangeQuery) (contracts.RefundSummary, error) {
	if err := q.Validate(); err != nil {
		return contracts.RefundSummary{}, err
	}
	qctx, _, done := r.begin(ctx, "Q6_refund_rate")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qRefundRate,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return contracts.RefundSummary{}, fmt.Errorf("clickhouse: refund rate: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanRefundSummary)
	if err != nil {
		return contracts.RefundSummary{}, fmt.Errorf("clickhouse: refund rate: %w", err)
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
	months = clampMonths(months)
	qctx, _, done := r.begin(ctx, "Q7_donor_retention")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qDonorRetention,
		ch.Named("assoc", associationID),
		namedTimestamp("from", monthsStart(months)),
		namedTimestamp("to", monthsEnd()),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: donor retention: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanDonorCohort)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: donor retention: %w", err)
	}
	return out, nil
}

// ActiveDonors is Q8.
func (r *Repository) ActiveDonors(ctx context.Context, q contracts.RangeQuery) ([]contracts.ActiveDonorPoint, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, _, done := r.begin(ctx, "Q8_active_donors")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qActiveDonors,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: active donors: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanActiveDonorPoint)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: active donors: %w", err)
	}
	return out, nil
}

// MarketerPerformance is Q9.
func (r *Repository) MarketerPerformance(ctx context.Context, q contracts.RangeQuery) ([]contracts.MarketerPerformance, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, _, done := r.begin(ctx, "Q9_marketer_performance")
	defer done()
	rows, err := r.conn.Query(finalContext(qctx), qMarketerPerformance,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: marketer performance: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanMarketerPerformance)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: marketer performance: %w", err)
	}
	return out, nil
}

// AuditActivity is Q10.
func (r *Repository) AuditActivity(ctx context.Context, q contracts.RangeQuery) ([]contracts.AuditActivityRow, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	qctx, _, done := r.begin(ctx, "Q10_audit_activity")
	defer done()
	// audit_logs is append-only: no FINAL.
	rows, err := r.conn.Query(qctx, qAuditActivity,
		ch.Named("assoc", q.AssociationID),
		namedTimestamp("from", q.From),
		namedTimestamp("to", q.To),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: audit activity: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanAuditActivityRow)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: audit activity: %w", err)
	}
	return out, nil
}

// OperatorAccess is Q10 for the platform view.
func (r *Repository) OperatorAccess(ctx context.Context, from, to time.Time, limit int) ([]contracts.OperatorAccessRow, error) {
	if from.IsZero() || to.IsZero() || !from.Before(to) {
		return nil, contracts.ErrInvalidRange
	}
	qctx, _, done := r.begin(ctx, "Q10_operator_access")
	defer done()
	// audit_logs is append-only: no FINAL.
	rows, err := r.conn.Query(qctx, qOperatorAccess,
		namedTimestamp("from", from),
		namedTimestamp("to", to),
		ch.Named("lim", clampLimit(limit)),
	)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: operator access: %w", err)
	}
	out, err := analytics.Collect(rows, analytics.ScanOperatorAccessRow)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: operator access: %w", err)
	}
	return out, nil
}

// Helpers -------------------------------------------------------------------

// finalContext marks call sites whose query uses FINAL. The settings it needs
// are already attached by begin; ch.WithSettings replaces rather than merges,
// so it must not attach a second settings map here.
func finalContext(ctx context.Context) context.Context { return ctx }

// namedTimestamp binds a {name:DateTime64(3)} parameter as UTC text with
// millisecond precision.
func namedTimestamp(name string, t time.Time) driver.NamedValue {
	return ch.Named(name, t.UTC().Format("2006-01-02 15:04:05.000"))
}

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

// clampLimit bounds a result-row limit into [1, 200] for the UInt32 query
// parameter.
func clampLimit(limit int) uint32 {
	if limit < 1 {
		return 1
	}
	if limit > 200 {
		return 200
	}
	return uint32(limit)
}

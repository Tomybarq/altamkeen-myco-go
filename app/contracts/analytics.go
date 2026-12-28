// Package contracts declares the repository boundaries of the application.
//
// Boundary contract (enforced by tests/boundary_test.go and the container
// bindings in bootstrap/providers.go):
//
//   - The OLTP repositories (associations, donors, causes, bonds, payments,
//     refunds, commissions, marketers) are backed by PostgreSQL (internal/orm)
//     and expose bounded, index-driven reads and transactional writes only.
//     They never expose a metric or an aggregation over a range.
//   - AnalyticsRepository is backed by the columnar store (ClickHouse, with a
//     Snowflake adapter as alternative). Every reporting/dashboard number in
//     the product — including the cause progress bar — is served through this
//     interface (docs/02 §7, Q1–Q10).
//   - Dashboard controllers depend on AnalyticsRepository only; they cannot
//     reach a PostgreSQL connection or ORM type.
//   - OLTP repositories never import the analytics packages, so an analytical
//     query cannot silently fall back to Postgres.
package contracts

import (
	"context"
	"errors"
	"time"
)

// ErrAssociationRequired is returned by analytics methods when AssociationID
// is zero (tenancy is enforced before any query is sent).
var ErrAssociationRequired = errors.New("analytics: association_id is required")

// ErrCauseRequired is returned by CauseProgressByID when causeID is zero.
var ErrCauseRequired = errors.New("analytics: cause_id is required")

// ErrInvalidRange is returned when a time range is empty or inverted.
var ErrInvalidRange = errors.New("analytics: invalid time range")

// ErrNotImplemented is returned by adapters that do not support a feature.
var ErrNotImplemented = errors.New("not implemented")

// RangeQuery is the common envelope for time-bounded analytical reads.
// For DateTime64 facts the range is half-open [From, To).
type RangeQuery struct {
	AssociationID uint64
	From          time.Time
	To            time.Time
}

// Validate enforces tenant scoping and range sanity before any query is sent.
func (q RangeQuery) Validate() error {
	if q.AssociationID == 0 {
		return ErrAssociationRequired
	}
	if q.From.IsZero() || q.To.IsZero() || !q.From.Before(q.To) {
		return ErrInvalidRange
	}
	return nil
}

// DonationPoint is one bucket of the donations time series (Q1): paid bonds
// grouped by day or month × currency × channel.
type DonationPoint struct {
	Day         time.Time `json:"day"`
	Currency    string    `json:"currency"`
	Channel     string    `json:"channel"`
	Bonds       uint64    `json:"bonds"`
	Donors      uint64    `json:"donors"`
	AmountMinor int64     `json:"amount_minor"`
}

// CauseProgress is one cause's fundraising progress (Q2). RaisedMinor combines
// direct bonds (donation_bonds.cause_id) and multi-line allocations
// (bond_items.cause_id) of paid bonds.
type CauseProgress struct {
	CauseID     uint64  `json:"cause_id"`
	TitleAr     string  `json:"title_ar"`
	TitleEn     string  `json:"title_en"`
	Category    string  `json:"category"`
	Currency    string  `json:"currency"`
	TargetMinor int64   `json:"target_amount_minor"`
	HasTarget   bool    `json:"has_target"`
	RaisedMinor int64   `json:"raised_minor"`
	Donations   uint64  `json:"donations"`
	ProgressPct float64 `json:"progress_pct"`
}

// BondFunnel is the issued → paid funnel and time-to-pay for bonds issued in
// the query window (Q3). A bond counts as paid once paid_at is set.
type BondFunnel struct {
	Issued            uint64  `json:"issued"`
	Paid              uint64  `json:"paid"`
	Cancelled         uint64  `json:"cancelled"`
	Refunded          uint64  `json:"refunded"`
	IssuedMinor       int64   `json:"issued_amount_minor"`
	PaidMinor         int64   `json:"paid_amount_minor"`
	PaidConversionPct float64 `json:"paid_conversion_pct"`
	AvgTimeToPaySec   float64 `json:"avg_time_to_pay_seconds"`
	P50TimeToPaySec   float64 `json:"p50_time_to_pay_seconds"`
	P90TimeToPaySec   float64 `json:"p90_time_to_pay_seconds"`
}

// DonationStats is the paid-donation value distribution for the window (Q4).
type DonationStats struct {
	Donations  uint64  `json:"donations"`
	TotalMinor int64   `json:"total_minor"`
	AvgMinor   float64 `json:"avg_minor"`
	P50Minor   float64 `json:"p50_minor"`
	P90Minor   float64 `json:"p90_minor"`
	P99Minor   float64 `json:"p99_minor"`
	MinMinor   int64   `json:"min_minor"`
	MaxMinor   int64   `json:"max_minor"`
}

// PaymentHealthRow is one (method × provider × hour) slice of charge
// collection outcomes (Q5).
type PaymentHealthRow struct {
	Method      string  `json:"method"`
	Provider    string  `json:"provider"`
	Hour        uint8   `json:"hour"`
	Attempts    uint64  `json:"attempts"`
	Succeeded   uint64  `json:"succeeded"`
	Failed      uint64  `json:"failed"`
	SuccessPct  float64 `json:"success_pct"`
	AmountMinor int64   `json:"amount_minor"`
}

// RefundSummary is the refund rate for the window (Q6): processed refunds
// requested in the window over captured charge volume created in the window.
type RefundSummary struct {
	Refunds         uint64  `json:"refunds"`
	RefundedMinor   int64   `json:"refunded_minor"`
	PendingRefunds  uint64  `json:"pending_refunds"`
	RejectedRefunds uint64  `json:"rejected_refunds"`
	CapturedCount   uint64  `json:"captured_count"`
	CapturedMinor   int64   `json:"captured_minor"`
	RefundRatePct   float64 `json:"refund_rate_pct"`
}

// DonorCohort is one row of the first-donation-month cohort retention grid
// (Q7). MonthOffset is months since the cohort month (0 = acquisition month).
type DonorCohort struct {
	CohortMonth  time.Time `json:"cohort_month"`
	MonthOffset  int32     `json:"month_offset"`
	Donors       uint64    `json:"donors"`
	AmountMinor  int64     `json:"amount_minor"`
	CohortSize   uint64    `json:"cohort_size"`
	RetentionPct float64   `json:"retention_pct"`
}

// ActiveDonorPoint is the distinct active donors and first-time donors per day
// (Q8).
type ActiveDonorPoint struct {
	Day          time.Time `json:"day"`
	ActiveDonors uint64    `json:"active_donors"`
	NewDonors    uint64    `json:"new_donors"`
}

// MarketerPerformance is one marketer's attributed donations and commission
// position for the window (Q9): accrued vs settled vs cancelled.
type MarketerPerformance struct {
	MarketerID       uint64 `json:"marketer_id"`
	MarketerName     string `json:"marketer_name"`
	Bonds            uint64 `json:"bonds"`
	DonationMinor    int64  `json:"donation_minor"`
	AccruedMinor     int64  `json:"accrued_minor"`
	SettledMinor     int64  `json:"settled_minor"`
	CancelledMinor   int64  `json:"cancelled_minor"`
	OutstandingMinor int64  `json:"outstanding_minor"`
	Entries          uint64 `json:"entries"`
}

// AuditActivityRow is one (day × actor scope × action) slice of an
// association's audit trail, including platform operators acting on its behalf
// (Q10).
type AuditActivityRow struct {
	Day    time.Time `json:"day"`
	Scope  string    `json:"actor_scope"`
	Action string    `json:"action"`
	Events uint64    `json:"events"`
	Actors uint64    `json:"actors"`
}

// OperatorAccessRow is one platform operator's actions inside an association
// (Q10, cross-association platform view).
type OperatorAccessRow struct {
	AssociationID   uint64    `json:"association_id"`
	AssociationName string    `json:"association_name"`
	OperatorUserID  uint64    `json:"operator_user_id"`
	Actions         uint64    `json:"actions"`
	LastActionAt    time.Time `json:"last_action_at"`
}

// AnalyticsRepository is the read-model contract for the columnar store.
// Implementations: internal/analytics/clickhouse (primary) and
// internal/analytics/snowflake (Snowflake alternative).
type AnalyticsRepository interface {
	// DailyDonations is Q1: paid donations per day × currency × channel.
	DailyDonations(ctx context.Context, q RangeQuery) ([]DonationPoint, error)
	// MonthlyDonations is Q1: paid donations per month × currency × channel
	// for the trailing months (including the current month).
	MonthlyDonations(ctx context.Context, associationID uint64, months int) ([]DonationPoint, error)
	// CauseProgress is Q2: fundraising progress per cause ranked by raised
	// amount, backed by the cause progress bar in the dashboard.
	CauseProgress(ctx context.Context, q RangeQuery, limit int) ([]CauseProgress, error)
	// CauseProgressByID is Q2 for a single cause (all time): the progress bar
	// on the cause page. A cause absent from the analytics dimension yields a
	// zero value with a nil error.
	CauseProgressByID(ctx context.Context, associationID, causeID uint64) (CauseProgress, error)
	// BondFunnel is Q3: issued → paid conversion and time-to-pay.
	BondFunnel(ctx context.Context, q RangeQuery) (BondFunnel, error)
	// DonationStats is Q4: average donation and percentiles.
	DonationStats(ctx context.Context, q RangeQuery) (DonationStats, error)
	// PaymentHealth is Q5: collection success by method × provider × hour.
	PaymentHealth(ctx context.Context, q RangeQuery) ([]PaymentHealthRow, error)
	// RefundRate is Q6: refunded volume over captured charge volume.
	RefundRate(ctx context.Context, q RangeQuery) (RefundSummary, error)
	// DonorRetention is Q7: first-donation-month cohorts and retention by
	// month offset for the trailing months.
	DonorRetention(ctx context.Context, associationID uint64, months int) ([]DonorCohort, error)
	// ActiveDonors is Q8: distinct active and first-time donors per day.
	ActiveDonors(ctx context.Context, q RangeQuery) ([]ActiveDonorPoint, error)
	// MarketerPerformance is Q9: attributed donations and accrued vs settled
	// commissions per marketer.
	MarketerPerformance(ctx context.Context, q RangeQuery) ([]MarketerPerformance, error)
	// AuditActivity is Q10: audit events per day × actor scope × action for an
	// association (own activity plus platform operators acting on its behalf).
	AuditActivity(ctx context.Context, q RangeQuery) ([]AuditActivityRow, error)
	// OperatorAccess is Q10: platform operator access across associations
	// (platform-scope view, not bound to a single association).
	OperatorAccess(ctx context.Context, from, to time.Time, limit int) ([]OperatorAccessRow, error)
}

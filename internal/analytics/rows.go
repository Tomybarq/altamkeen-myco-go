// Package analytics holds store-agnostic helpers shared by the columnar
// adapters: the minimal Rows cursor and one scanning function per query-catalog
// row shape. Adapters only supply dialect-specific SQL and parameters, which
// keeps the ClickHouse and Snowflake implementations consistent.
//
// Every scanner documents the exact column order its SELECT must project, and
// scans into wire types both drivers agree on (time.Time for Date/DateTime,
// uint64/int64 for integers, float64 for ratios and percentiles, string for
// LowCardinality/FixedString columns).
package analytics

import (
	"fmt"
	"math"

	"github.com/altamkeen/myco/app/contracts"
)

// Rows is the cursor contract satisfied by both clickhouse-go v2 rows and
// database/sql rows.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close() error
}

// Collect drains rows into a slice using scan for each row.
func Collect[T any](rows Rows, scan func(Rows) (T, error)) ([]T, error) {
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ScanDonationPoint scans (day, currency, channel, bonds, donors, amount_minor).
func ScanDonationPoint(r Rows) (contracts.DonationPoint, error) {
	var v contracts.DonationPoint
	if err := r.Scan(&v.Day, &v.Currency, &v.Channel, &v.Bonds, &v.Donors, &v.AmountMinor); err != nil {
		return v, fmt.Errorf("scan donation point: %w", err)
	}
	return v, nil
}

// ScanCauseProgress scans (cause_id, title_ar, title_en, category, currency,
// target_amount_minor, has_target, raised_minor, donations, progress_pct).
func ScanCauseProgress(r Rows) (contracts.CauseProgress, error) {
	var v contracts.CauseProgress
	var hasTarget uint8
	if err := r.Scan(&v.CauseID, &v.TitleAr, &v.TitleEn, &v.Category, &v.Currency,
		&v.TargetMinor, &hasTarget, &v.RaisedMinor, &v.Donations, &v.ProgressPct); err != nil {
		return v, fmt.Errorf("scan cause progress: %w", err)
	}
	v.HasTarget = hasTarget != 0
	return v, nil
}

// ScanBondFunnel scans (issued, paid, cancelled, refunded, issued_minor,
// paid_minor, paid_conversion_pct, avg_time_to_pay_sec, p50_time_to_pay_sec,
// p90_time_to_pay_sec).
func ScanBondFunnel(r Rows) (contracts.BondFunnel, error) {
	var v contracts.BondFunnel
	if err := r.Scan(&v.Issued, &v.Paid, &v.Cancelled, &v.Refunded,
		&v.IssuedMinor, &v.PaidMinor, &v.PaidConversionPct,
		&v.AvgTimeToPaySec, &v.P50TimeToPaySec, &v.P90TimeToPaySec); err != nil {
		return v, fmt.Errorf("scan bond funnel: %w", err)
	}
	return v, nil
}

// ScanDonationStats scans (donations, total_minor, avg_minor, p50_minor,
// p90_minor, p99_minor, min_minor, max_minor).
func ScanDonationStats(r Rows) (contracts.DonationStats, error) {
	var v contracts.DonationStats
	if err := r.Scan(&v.Donations, &v.TotalMinor, &v.AvgMinor,
		&v.P50Minor, &v.P90Minor, &v.P99Minor, &v.MinMinor, &v.MaxMinor); err != nil {
		return v, fmt.Errorf("scan donation stats: %w", err)
	}
	return v, nil
}

// ScanPaymentHealthRow scans (method, provider, hour, attempts, succeeded,
// failed, success_pct, amount_minor).
func ScanPaymentHealthRow(r Rows) (contracts.PaymentHealthRow, error) {
	var v contracts.PaymentHealthRow
	if err := r.Scan(&v.Method, &v.Provider, &v.Hour, &v.Attempts, &v.Succeeded,
		&v.Failed, &v.SuccessPct, &v.AmountMinor); err != nil {
		return v, fmt.Errorf("scan payment health: %w", err)
	}
	return v, nil
}

// ScanRefundSummary scans (refunds, refunded_minor, pending_refunds,
// rejected_refunds, captured_count, captured_minor, refund_rate_pct).
func ScanRefundSummary(r Rows) (contracts.RefundSummary, error) {
	var v contracts.RefundSummary
	if err := r.Scan(&v.Refunds, &v.RefundedMinor, &v.PendingRefunds, &v.RejectedRefunds,
		&v.CapturedCount, &v.CapturedMinor, &v.RefundRatePct); err != nil {
		return v, fmt.Errorf("scan refund summary: %w", err)
	}
	return v, nil
}

// ScanDonorCohort scans (cohort_month, month_offset, donors, amount_minor,
// cohort_size, retention_pct). month_offset is read as int64 because
// database/sql drivers report Snowflake's integer arithmetic that way.
func ScanDonorCohort(r Rows) (contracts.DonorCohort, error) {
	var v contracts.DonorCohort
	var offset int64
	if err := r.Scan(&v.CohortMonth, &offset, &v.Donors, &v.AmountMinor,
		&v.CohortSize, &v.RetentionPct); err != nil {
		return v, fmt.Errorf("scan donor cohort: %w", err)
	}
	if offset < math.MinInt32 || offset > math.MaxInt32 {
		return v, fmt.Errorf("scan donor cohort: month_offset %d out of int32 range", offset)
	}
	v.MonthOffset = int32(offset)
	return v, nil
}

// ScanActiveDonorPoint scans (day, active_donors, new_donors).
func ScanActiveDonorPoint(r Rows) (contracts.ActiveDonorPoint, error) {
	var v contracts.ActiveDonorPoint
	if err := r.Scan(&v.Day, &v.ActiveDonors, &v.NewDonors); err != nil {
		return v, fmt.Errorf("scan active donor point: %w", err)
	}
	return v, nil
}

// ScanMarketerPerformance scans (marketer_id, marketer_name, bonds,
// donation_minor, accrued_minor, settled_minor, cancelled_minor,
// outstanding_minor, entries).
func ScanMarketerPerformance(r Rows) (contracts.MarketerPerformance, error) {
	var v contracts.MarketerPerformance
	if err := r.Scan(&v.MarketerID, &v.MarketerName, &v.Bonds, &v.DonationMinor,
		&v.AccruedMinor, &v.SettledMinor, &v.CancelledMinor, &v.OutstandingMinor, &v.Entries); err != nil {
		return v, fmt.Errorf("scan marketer performance: %w", err)
	}
	return v, nil
}

// ScanAuditActivityRow scans (day, actor_scope, action, events, actors).
func ScanAuditActivityRow(r Rows) (contracts.AuditActivityRow, error) {
	var v contracts.AuditActivityRow
	if err := r.Scan(&v.Day, &v.Scope, &v.Action, &v.Events, &v.Actors); err != nil {
		return v, fmt.Errorf("scan audit activity: %w", err)
	}
	return v, nil
}

// ScanOperatorAccessRow scans (association_id, association_name,
// operator_user_id, actions, last_action_at).
func ScanOperatorAccessRow(r Rows) (contracts.OperatorAccessRow, error) {
	var v contracts.OperatorAccessRow
	if err := r.Scan(&v.AssociationID, &v.AssociationName, &v.OperatorUserID,
		&v.Actions, &v.LastActionAt); err != nil {
		return v, fmt.Errorf("scan operator access: %w", err)
	}
	return v, nil
}

package cache

import (
	"context"
	"time"

	"github.com/altamkeen/myco/app/contracts"
)

type rangeArgs struct {
	Q     contracts.RangeQuery
	Limit int `json:",omitempty"`
}

func rangeCall[T any](ctx context.Context, r *Repo, method string, q contracts.RangeQuery, limit int,
	call func(context.Context, contracts.RangeQuery) (T, error)) (T, error) {
	if err := validate(q); err != nil {
		var zero T
		return zero, err
	}
	q = norm(q)
	return cached(ctx, r, scopeOf(q.AssociationID), method, rangeArgs{Q: q, Limit: limit},
		func(c context.Context) (T, error) { return call(c, q) })
}

// DailyDonations is Q1 (daily), cached.
func (r *Repo) DailyDonations(ctx context.Context, q contracts.RangeQuery) ([]contracts.DonationPoint, error) {
	return rangeCall(ctx, r, "DailyDonations", q, 0, r.inner.DailyDonations)
}

// MonthlyDonations is Q1 (monthly), cached.
func (r *Repo) MonthlyDonations(ctx context.Context, assoc uint64, months int) ([]contracts.DonationPoint, error) {
	if err := needAssoc(assoc); err != nil {
		return nil, err
	}
	return cached(ctx, r, scopeOf(assoc), "MonthlyDonations", months,
		func(c context.Context) ([]contracts.DonationPoint, error) {
			return r.inner.MonthlyDonations(c, assoc, months)
		})
}

// CauseProgress is Q2 (ranked), cached.
func (r *Repo) CauseProgress(ctx context.Context, q contracts.RangeQuery, limit int) ([]contracts.CauseProgress, error) {
	return rangeCall(ctx, r, "CauseProgress", q, limit,
		func(c context.Context, q contracts.RangeQuery) ([]contracts.CauseProgress, error) {
			return r.inner.CauseProgress(c, q, limit)
		})
}

// CauseProgressByID is Q2 for one cause, cached briefly (progress bar).
func (r *Repo) CauseProgressByID(ctx context.Context, assoc, causeID uint64) (contracts.CauseProgress, error) {
	if err := needAssoc(assoc); err != nil {
		return contracts.CauseProgress{}, err
	}
	if causeID == 0 {
		return contracts.CauseProgress{}, contracts.ErrCauseRequired
	}
	return cached(ctx, r, scopeOf(assoc), "CauseProgressByID", causeID,
		func(c context.Context) (contracts.CauseProgress, error) {
			return r.inner.CauseProgressByID(c, assoc, causeID)
		})
}

// BondFunnel is Q3, cached.
func (r *Repo) BondFunnel(ctx context.Context, q contracts.RangeQuery) (contracts.BondFunnel, error) {
	return rangeCall(ctx, r, "BondFunnel", q, 0, r.inner.BondFunnel)
}

// DonationStats is Q4, cached.
func (r *Repo) DonationStats(ctx context.Context, q contracts.RangeQuery) (contracts.DonationStats, error) {
	return rangeCall(ctx, r, "DonationStats", q, 0, r.inner.DonationStats)
}

// PaymentHealth is Q5, cached.
func (r *Repo) PaymentHealth(ctx context.Context, q contracts.RangeQuery) ([]contracts.PaymentHealthRow, error) {
	return rangeCall(ctx, r, "PaymentHealth", q, 0, r.inner.PaymentHealth)
}

// RefundRate is Q6, cached.
func (r *Repo) RefundRate(ctx context.Context, q contracts.RangeQuery) (contracts.RefundSummary, error) {
	return rangeCall(ctx, r, "RefundRate", q, 0, r.inner.RefundRate)
}

// DonorRetention is Q7, cached.
func (r *Repo) DonorRetention(ctx context.Context, assoc uint64, months int) ([]contracts.DonorCohort, error) {
	if err := needAssoc(assoc); err != nil {
		return nil, err
	}
	return cached(ctx, r, scopeOf(assoc), "DonorRetention", months,
		func(c context.Context) ([]contracts.DonorCohort, error) {
			return r.inner.DonorRetention(c, assoc, months)
		})
}

// ActiveDonors is Q8, cached.
func (r *Repo) ActiveDonors(ctx context.Context, q contracts.RangeQuery) ([]contracts.ActiveDonorPoint, error) {
	return rangeCall(ctx, r, "ActiveDonors", q, 0, r.inner.ActiveDonors)
}

// MarketerPerformance is Q9, cached.
func (r *Repo) MarketerPerformance(ctx context.Context, q contracts.RangeQuery) ([]contracts.MarketerPerformance, error) {
	return rangeCall(ctx, r, "MarketerPerformance", q, 0, r.inner.MarketerPerformance)
}

// AuditActivity is Q10, cached.
func (r *Repo) AuditActivity(ctx context.Context, q contracts.RangeQuery) ([]contracts.AuditActivityRow, error) {
	return rangeCall(ctx, r, "AuditActivity", q, 0, r.inner.AuditActivity)
}

// OperatorAccess is Q10 (platform scope), cached under "platform".
func (r *Repo) OperatorAccess(ctx context.Context, from, to time.Time, limit int) ([]contracts.OperatorAccessRow, error) {
	from, to = minute(from), minute(to)
	if from.IsZero() || !from.Before(to) {
		return nil, contracts.ErrInvalidRange
	}
	args := struct {
		From, To time.Time
		Limit    int
	}{from, to, limit}
	return cached(ctx, r, "platform", "OperatorAccess", args,
		func(c context.Context) ([]contracts.OperatorAccessRow, error) {
			return r.inner.OperatorAccess(c, from, to, limit)
		})
}

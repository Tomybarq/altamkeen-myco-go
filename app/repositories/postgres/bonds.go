// Package postgres holds the OLTP repositories. Every read is bounded and
// index-driven; every call runs in a tenant transaction (RLS). This package
// must never import internal/analytics (see tests/boundary_test.go).
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/orm"
)

// BondRepo implements contracts.BondRepository on an app_rw pool.
type BondRepo struct{ db *orm.DB }

// NewBondRepo returns a repository bound to db (must log in as app_rw).
func NewBondRepo(db *orm.DB) *BondRepo { return &BondRepo{db: db} }

var _ contracts.BondRepository = (*BondRepo)(nil)

const bondCols = `id, public_id::text, association_id, donor_id, cause_id, marketer_id,
  bond_number, channel, amount_minor, currency, status, issued_at, paid_at`

type scanner interface{ Scan(dest ...any) error }

func scanBond(s scanner) (contracts.Bond, error) {
	var (
		b               contracts.Bond
		cause, marketer sql.NullInt64
		paidAt          sql.NullTime
	)
	if err := s.Scan(&b.ID, &b.PublicID, &b.AssociationID, &b.DonorID, &cause, &marketer,
		&b.BondNumber, &b.Channel, &b.AmountMinor, &b.Currency, &b.Status, &b.IssuedAt, &paidAt); err != nil {
		return contracts.Bond{}, err
	}
	if cause.Valid {
		v := cause.Int64
		b.CauseID = &v
	}
	if marketer.Valid {
		v := marketer.Int64
		b.MarketerID = &v
	}
	if paidAt.Valid {
		v := paidAt.Time
		b.PaidAt = &v
	}
	b.Currency = strings.TrimSpace(b.Currency)
	return b, nil
}

func clamp(limit int) int {
	if limit <= 0 {
		return 20
	}
	if limit > contracts.MaxPageSize {
		return contracts.MaxPageSize
	}
	return limit
}

func (r *BondRepo) one(ctx context.Context, assoc int64, where string, arg any) (contracts.Bond, error) {
	var b contracts.Bond
	err := r.db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
		var err error
		b, err = scanBond(tx.QueryRowContext(ctx,
			"SELECT "+bondCols+" FROM donation_bonds WHERE association_id = $1 AND "+where, assoc, arg))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return contracts.Bond{}, contracts.ErrBondNotFound
	}
	return b, err
}

// Find reads one bond by id (PK + RLS).
func (r *BondRepo) Find(ctx context.Context, assoc, bondID int64) (contracts.Bond, error) {
	return r.one(ctx, assoc, "id = $2", bondID)
}

// FindByNumber reads one bond by its number (bonds_assoc_number_uq).
func (r *BondRepo) FindByNumber(ctx context.Context, assoc int64, number string) (contracts.Bond, error) {
	return r.one(ctx, assoc, "bond_number = $2", strings.TrimSpace(number))
}

// List returns one keyset page, newest first (bonds_list_idx).
func (r *BondRepo) List(ctx context.Context, assoc int64, after *contracts.BondCursor, limit int) (contracts.BondPage, error) {
	limit = clamp(limit)
	q := "SELECT " + bondCols + " FROM donation_bonds WHERE association_id = $1"
	args := []any{assoc}
	if after != nil {
		q += " AND (issued_at, id) < ($2, $3)"
		args = append(args, after.IssuedAt, after.ID)
	}
	q += fmt.Sprintf(" ORDER BY issued_at DESC, id DESC LIMIT %d", limit+1)

	var page contracts.BondPage
	err := r.db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
		items, err := queryBonds(ctx, tx, q, args...)
		page.Items = items
		return err
	})
	if err != nil {
		return contracts.BondPage{}, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.Next = &contracts.BondCursor{IssuedAt: last.IssuedAt, ID: last.ID}
	}
	return page, nil
}

// ForDonor returns the donor's latest bonds (bonds_donor_idx).
func (r *BondRepo) ForDonor(ctx context.Context, assoc, donorID int64, limit int) ([]contracts.Bond, error) {
	var out []contracts.Bond
	err := r.db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
		var err error
		out, err = queryBonds(ctx, tx, "SELECT "+bondCols+
			` FROM donation_bonds WHERE association_id = $1 AND donor_id = $2
			  ORDER BY issued_at DESC LIMIT $3`, assoc, donorID, clamp(limit))
		return err
	})
	return out, err
}

func queryBonds(ctx context.Context, ex orm.Executor, q string, args ...any) ([]contracts.Bond, error) {
	rows, err := ex.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]contracts.Bond, 0, 32)
	for rows.Next() {
		b, err := scanBond(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

var channels = map[string]bool{"web": true, "api": true, "pos": true, "mobile": true, "field": true, "bank_transfer": true}

func allocationsFor(in contracts.IssueBond) ([]contracts.Allocation, error) {
	if in.DonorID <= 0 || in.AmountMinor <= 0 || len(in.Currency) != 3 || !channels[in.Channel] {
		return nil, fmt.Errorf("%w: donor, positive amount, 3-letter currency and a known channel are required", contracts.ErrInvalidBond)
	}
	if len(in.Items) == 0 {
		var cause int64
		if in.CauseID != nil {
			cause = *in.CauseID
		}
		return []contracts.Allocation{{CauseID: cause, AmountMinor: in.AmountMinor}}, nil
	}
	if len(in.Items) > contracts.MaxPageSize {
		return nil, fmt.Errorf("%w: too many items", contracts.ErrInvalidBond)
	}
	var sum int64
	for _, it := range in.Items {
		if it.CauseID <= 0 || it.AmountMinor <= 0 {
			return nil, fmt.Errorf("%w: every item needs a cause and a positive amount", contracts.ErrInvalidBond)
		}
		sum += it.AmountMinor
	}
	if sum != in.AmountMinor {
		return nil, fmt.Errorf("%w: items sum %d != bond amount %d", contracts.ErrInvalidBond, sum, in.AmountMinor)
	}
	return in.Items, nil
}

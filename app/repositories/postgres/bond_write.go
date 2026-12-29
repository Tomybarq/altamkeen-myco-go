package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/orm"
)

var methods = map[string]bool{"card": true, "mada": true, "apple_pay": true, "stc_pay": true,
	"sadad": true, "bank_transfer": true, "cash": true, "wallet": true}

func bondPayload(b contracts.Bond, eventType string, at string, allocs []contracts.Allocation) bondEvent {
	a := make([]allocationJSON, len(allocs))
	for i, x := range allocs {
		a[i] = allocationJSON{CauseID: x.CauseID, AmountMinor: x.AmountMinor}
	}
	return bondEvent{
		SchemaVersion: 1, EventID: eventID("bond", b.ID, eventType).String(), EventType: eventType,
		EventAt: at, AssociationID: b.AssociationID, BondID: b.ID, IssuedAt: ts(b.IssuedAt),
		DonorID: b.DonorID, CauseID: b.CauseID, MarketerID: b.MarketerID, Channel: b.Channel,
		Currency: b.Currency, AmountMinor: b.AmountMinor, Allocations: a,
	}
}

// Issue writes the bond with the next gapless number, its items and the
// bond.issued outbox event in one tenant transaction. A rollback also rolls
// the number back (bond_number_sequences row lock, not a SEQUENCE).
func (r *BondRepo) Issue(ctx context.Context, assoc int64, in contracts.IssueBond) (contracts.Bond, error) {
	allocs, err := allocationsFor(in)
	if err != nil {
		return contracts.Bond{}, err
	}
	pub, err := uuid.NewV7()
	if err != nil {
		return contracts.Bond{}, err
	}
	var b contracts.Bond
	err = r.db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
		var err error
		b, err = scanBond(tx.QueryRowContext(ctx, `INSERT INTO donation_bonds
		  (public_id, association_id, donor_id, cause_id, marketer_id, bond_number, channel, amount_minor, currency)
		  VALUES ($1, $2, $3, $4, $5, next_bond_number($2), $6, $7, $8)
		  RETURNING `+bondCols,
			pub.String(), assoc, in.DonorID, in.CauseID, in.MarketerID,
			in.Channel, in.AmountMinor, strings.ToUpper(in.Currency)))
		if err != nil {
			return fmt.Errorf("issue bond: %w", err)
		}
		for i, it := range in.Items {
			if _, err := tx.ExecContext(ctx, `INSERT INTO bond_items
			  (association_id, bond_id, cause_id, line_no, description, amount_minor)
			  VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)`,
				assoc, b.ID, it.CauseID, i+1, it.Description, it.AmountMinor); err != nil {
				return fmt.Errorf("issue bond item %d: %w", i+1, err)
			}
		}
		return writeOutbox(ctx, tx, eventID("bond", b.ID, "bond.issued"), assoc, "bond", b.ID,
			"bond.issued", bondPayload(b, "bond.issued", ts(b.IssuedAt), allocs))
	})
	return b, err
}

// Pay moves an issued bond to paid, records the succeeded charge and writes
// bond.paid + payment.succeeded outbox events in one tenant transaction.
func (r *BondRepo) Pay(ctx context.Context, assoc, bondID int64, c contracts.Charge) (contracts.Bond, error) {
	if !methods[c.Method] || c.Provider == "" {
		return contracts.Bond{}, fmt.Errorf("%w: known payment method and provider are required", contracts.ErrInvalidBond)
	}
	pub, err := uuid.NewV7()
	if err != nil {
		return contracts.Bond{}, err
	}
	var b contracts.Bond
	err = r.db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
		var err error
		b, err = scanBond(tx.QueryRowContext(ctx, `UPDATE donation_bonds
		  SET status = 'paid', paid_at = now()
		  WHERE association_id = $1 AND id = $2 AND status = 'issued'
		  RETURNING `+bondCols, assoc, bondID))
		if errors.Is(err, sql.ErrNoRows) {
			var status string
			if e := tx.QueryRowContext(ctx, `SELECT status FROM donation_bonds
			  WHERE association_id = $1 AND id = $2`, assoc, bondID).Scan(&status); errors.Is(e, sql.ErrNoRows) {
				return contracts.ErrBondNotFound
			} else if e != nil {
				return e
			}
			return contracts.ErrBondState
		}
		if err != nil {
			return fmt.Errorf("pay bond: %w", err)
		}

		allocs, err := bondAllocations(ctx, tx, b)
		if err != nil {
			return err
		}

		var (
			paymentID int64
			createdAt = b.IssuedAt
		)
		ref := sql.NullString{String: c.ProviderRef, Valid: c.ProviderRef != ""}
		if err := tx.QueryRowContext(ctx, `INSERT INTO payments
		  (public_id, association_id, bond_id, kind, method, provider, provider_ref, status, amount_minor, currency)
		  VALUES ($1, $2, $3, 'charge', $4, $5, $6, 'succeeded', $7, $8)
		  RETURNING id, created_at`,
			pub.String(), assoc, b.ID, c.Method, c.Provider, ref, b.AmountMinor, b.Currency,
		).Scan(&paymentID, &createdAt); err != nil {
			return fmt.Errorf("record payment: %w", err)
		}

		paidAt := ts(*b.PaidAt)
		if err := writeOutbox(ctx, tx, eventID("bond", b.ID, "bond.paid"), assoc, "bond", b.ID,
			"bond.paid", bondPayload(b, "bond.paid", paidAt, allocs)); err != nil {
			return err
		}
		return writeOutbox(ctx, tx, eventID("payment", paymentID, "succeeded"), assoc, "payment", paymentID,
			"payment.succeeded", paymentEvent{
				SchemaVersion: 1, EventID: eventID("payment", paymentID, "succeeded").String(),
				EventType: "payment.succeeded", EventAt: ts(createdAt), AssociationID: assoc,
				PaymentID: paymentID, BondID: b.ID, Kind: "charge", Method: c.Method,
				Provider: c.Provider, Status: "succeeded", Currency: b.Currency, AmountMinor: b.AmountMinor,
			})
	})
	return b, err
}

// bondAllocations reads the bond's items (bond_items_line_uq); a bond without
// items is one allocation to its cause (0 = general).
func bondAllocations(ctx context.Context, tx *orm.Tx, b contracts.Bond) ([]contracts.Allocation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT cause_id, amount_minor FROM bond_items
	  WHERE association_id = $1 AND bond_id = $2 ORDER BY line_no LIMIT 100`, b.AssociationID, b.ID)
	if err != nil {
		return nil, fmt.Errorf("read bond items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []contracts.Allocation
	for rows.Next() {
		var a contracts.Allocation
		if err := rows.Scan(&a.CauseID, &a.AmountMinor); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		var cause int64
		if b.CauseID != nil {
			cause = *b.CauseID
		}
		out = []contracts.Allocation{{CauseID: cause, AmountMinor: b.AmountMinor}}
	}
	return out, nil
}

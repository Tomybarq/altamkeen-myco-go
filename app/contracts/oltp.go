package contracts

import (
	"context"
	"errors"
	"time"
)

// OLTP contracts: bounded, index-driven reads and writes on PostgreSQL only.
// Nothing here aggregates; totals, trends and rankings live behind
// AnalyticsRepository (ClickHouse).

var (
	// ErrBondNotFound means no bond with that id/number is visible to the association.
	ErrBondNotFound = errors.New("bond not found")
	// ErrBondState means the requested lifecycle transition is not allowed.
	ErrBondState = errors.New("bond is not in a state that allows this action")
	// ErrInvalidBond means the issue request failed validation.
	ErrInvalidBond = errors.New("invalid bond request")
)

// MaxPageSize caps every OLTP list read.
const MaxPageSize = 100

// Bond is one donation bond as the association sees it (no donor PII).
type Bond struct {
	ID            int64
	PublicID      string
	AssociationID int64
	DonorID       int64
	CauseID       *int64
	MarketerID    *int64
	BondNumber    string
	Channel       string
	AmountMinor   int64
	Currency      string
	Status        string
	IssuedAt      time.Time
	PaidAt        *time.Time
}

// BondCursor is a keyset position on (issued_at DESC, id DESC).
type BondCursor struct {
	IssuedAt time.Time
	ID       int64
}

// BondPage is one keyset page; Next is nil on the last page.
type BondPage struct {
	Items []Bond
	Next  *BondCursor
}

// Allocation splits a bond across causes. CauseID 0 = general donation.
type Allocation struct {
	CauseID     int64
	AmountMinor int64
	Description string
}

// IssueBond is the input for issuing a bond. Items may be empty: the bond is
// then a single allocation to CauseID (or general when CauseID is nil).
type IssueBond struct {
	DonorID     int64
	CauseID     *int64
	MarketerID  *int64
	Channel     string
	AmountMinor int64
	Currency    string
	Items       []Allocation
}

// Charge is a successful payment reported by the gateway.
type Charge struct {
	Method      string // card, mada, apple_pay, stc_pay, sadad, bank_transfer, cash, wallet
	Provider    string
	ProviderRef string
}

// BondRepository is the association-scoped OLTP access to bonds.
type BondRepository interface {
	Find(ctx context.Context, associationID, bondID int64) (Bond, error)
	FindByNumber(ctx context.Context, associationID int64, number string) (Bond, error)
	List(ctx context.Context, associationID int64, after *BondCursor, limit int) (BondPage, error)
	ForDonor(ctx context.Context, associationID, donorID int64, limit int) ([]Bond, error)
	// Issue takes the next gapless number and writes the bond.issued outbox event
	// in the same transaction.
	Issue(ctx context.Context, associationID int64, in IssueBond) (Bond, error)
	// Pay moves issued -> paid, records the payment and writes bond.paid and
	// payment.succeeded outbox events in the same transaction.
	Pay(ctx context.Context, associationID, bondID int64, c Charge) (Bond, error)
}

// LabelDirectory resolves display names for ids returned by analytics
// (ClickHouse holds no names, PDPL). At most MaxPageSize ids per call.
type LabelDirectory interface {
	MarketerNames(ctx context.Context, associationID int64, ids []int64) (map[int64]string, error)
	CauseNames(ctx context.Context, associationID int64, ids []int64) (map[int64]string, error)
}

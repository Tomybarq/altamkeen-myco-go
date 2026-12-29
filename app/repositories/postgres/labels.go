package postgres

import (
	"context"
	"fmt"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/orm"
)

// Labels implements contracts.LabelDirectory: bounded IN-list lookups by
// primary key, used to put names on ids that analytics returns.
type Labels struct{ db *orm.DB }

// NewLabels returns a label directory bound to an app_rw pool.
func NewLabels(db *orm.DB) *Labels { return &Labels{db: db} }

var _ contracts.LabelDirectory = (*Labels)(nil)

// MarketerNames resolves marketer names visible to the association
// (own marketers plus linked platform marketers, enforced by RLS).
func (l *Labels) MarketerNames(ctx context.Context, assoc int64, ids []int64) (map[int64]string, error) {
	return l.names(ctx, assoc, ids,
		`SELECT id, full_name FROM marketers WHERE id = ANY($1) AND deleted_at IS NULL`)
}

// CauseNames resolves the Arabic titles of the association's causes.
func (l *Labels) CauseNames(ctx context.Context, assoc int64, ids []int64) (map[int64]string, error) {
	return l.names(ctx, assoc, ids,
		`SELECT id, title_ar FROM donation_causes WHERE id = ANY($1)`)
}

func (l *Labels) names(ctx context.Context, assoc int64, ids []int64, q string) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > contracts.MaxPageSize {
		return nil, fmt.Errorf("labels: at most %d ids per call, got %d", contracts.MaxPageSize, len(ids))
	}
	err := l.db.TenantTx(ctx, assoc, func(tx *orm.Tx) error {
		rows, err := tx.QueryContext(ctx, q, ids)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				id   int64
				name string
			)
			if err := rows.Scan(&id, &name); err != nil {
				return err
			}
			out[id] = name
		}
		return rows.Err()
	})
	return out, err
}

package orm

import (
	"context"
	"errors"
	"fmt"
	"strconv"
)

// ErrNoTenant is returned when a tenant transaction is requested without a
// positive association id. RLS would fail closed anyway (unset => NULL => no
// rows); this turns a silent empty result into an explicit error.
var ErrNoTenant = errors.New("orm: association id required for a tenant transaction")

// TenantTx runs fn inside a transaction scoped to one association. The pool
// must log in as app_rw (never a superuser or a BYPASSRLS role): Row-Level
// Security reads the id through app_current_association().
//
// set_config(..., true) is transaction-local, so the value is discarded at
// COMMIT/ROLLBACK and can never leak to the next borrower of the connection.
func (db *DB) TenantTx(ctx context.Context, associationID int64, fn func(tx *Tx) error) error {
	if associationID <= 0 {
		return ErrNoTenant
	}
	return db.Transaction(ctx, func(tx *Tx) error {
		if _, err := tx.ExecContext(ctx,
			"SELECT set_config('app.association_id', $1, true)",
			strconv.FormatInt(associationID, 10)); err != nil {
			return fmt.Errorf("orm: set tenant: %w", err)
		}
		return fn(tx)
	})
}

// PlatformTx runs fn for Bayt Al-Tamkeen operator requests. The pool must log
// in as app_platform, whose RLS policies allow every association; every write
// through it must also write an audit_logs row (actor_scope = 'platform').
// No tenant GUC is set, so a platform pool cannot be mistaken for app_rw.
func (db *DB) PlatformTx(ctx context.Context, fn func(tx *Tx) error) error {
	return db.Transaction(ctx, fn)
}

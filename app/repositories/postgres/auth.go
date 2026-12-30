package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"strings"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/orm"
)

// AuthRepo implements contracts.AuthStore over the app_rw pool, plus the
// optional app_platform pool for operator audit rows (ADR-0006).
type AuthRepo struct {
	db       *orm.DB
	platform *orm.DB
}

// NewAuthRepo binds the login store to an app_rw pool; platform may be nil.
func NewAuthRepo(db, platform *orm.DB) *AuthRepo { return &AuthRepo{db: db, platform: platform} }

var _ contracts.AuthStore = (*AuthRepo)(nil)

const maxUserAgent = 512

// AssociationIDByCode resolves a code through auth_find_association() (0017).
func (r *AuthRepo) AssociationIDByCode(ctx context.Context, code string) (int64, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" || len(code) > 10 {
		return 0, nil
	}
	var id sql.NullInt64
	if err := r.db.QueryRowContext(ctx, `SELECT auth_find_association($1)`, code).Scan(&id); err != nil {
		return 0, fmt.Errorf("auth: find association: %w", err)
	}
	if !id.Valid {
		return 0, nil
	}
	return id.Int64, nil
}

const insertAuthAudit = `
INSERT INTO audit_logs (association_id, actor_user_id, actor_scope, action, subject_type, subject_id,
                        request_id, ip, user_agent, changes)
VALUES ($1, $2, $3, $4, 'user', $2, NULLIF($5, ''), NULLIF($6, '')::inet, NULLIF($7, ''), $8::jsonb)`

// RecordAuthEvent writes the audit row (and last_login_at on success) inside
// the association's tenant transaction, or through app_platform for
// operator logins.
func (r *AuthRepo) RecordAuthEvent(ctx context.Context, ev contracts.AuthEvent) error {
	changes, err := authChanges(ev.Reason)
	if err != nil {
		return err
	}
	write := func(tx *orm.Tx, assoc any, scope string) error {
		if _, err := tx.ExecContext(ctx, insertAuthAudit, assoc, nullID(ev.UserID), scope, ev.Action,
			ev.RequestID, cleanIP(ev.IP), truncate(ev.UserAgent, maxUserAgent), changes); err != nil {
			return fmt.Errorf("auth: write audit: %w", err)
		}
		if ev.Action == contracts.AuditLoginSucceeded && ev.UserID > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, ev.UserID); err != nil {
				return fmt.Errorf("auth: stamp last login: %w", err)
			}
		}
		return nil
	}
	if ev.AssociationID > 0 {
		return r.db.TenantTx(ctx, ev.AssociationID, func(tx *orm.Tx) error {
			return write(tx, ev.AssociationID, "association")
		})
	}
	if r.platform == nil {
		return contracts.ErrPlatformAuditUnavailable
	}
	return r.platform.PlatformTx(ctx, func(tx *orm.Tx) error {
		return write(tx, nil, "platform")
	})
}

// authChanges is the audit payload: only the failure reason, never the
// submitted email or password.
func authChanges(reason string) (any, error) {
	if reason == "" {
		return nil, nil
	}
	b, err := json.Marshal(map[string]string{"reason": reason})
	if err != nil {
		return nil, fmt.Errorf("auth: encode audit changes: %w", err)
	}
	return string(b), nil
}

func nullID(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}

// cleanIP keeps a value Postgres accepts as inet, or "" (stored as NULL).
func cleanIP(ip string) string {
	ip = strings.TrimSpace(ip)
	if net.ParseIP(ip) == nil {
		return ""
	}
	return ip
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	for len(string(r)) > n {
		r = r[:len(r)-1]
	}
	return string(r)
}

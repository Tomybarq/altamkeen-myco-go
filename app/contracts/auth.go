package contracts

import (
	"context"
	"errors"
)

// ErrPlatformAuditUnavailable is returned by AuthStore.RecordAuthEvent for a
// platform event when no app_platform pool is configured (PLATFORM_DSN):
// app_rw cannot write audit rows without an association (RLS).
var ErrPlatformAuditUnavailable = errors.New("auth: platform audit needs the app_platform pool (PLATFORM_DSN)")

// Audit actions written for the web login flow (audit_logs.action).
const (
	AuditLoginSucceeded = "auth.login.succeeded"
	AuditLoginFailed    = "auth.login.failed"
	AuditLogout         = "auth.logout"
)

// AuthEvent is one audited login, failed login or logout. AssociationID 0
// means a platform (Bayt Al-Tamkeen operator) login; UserID 0 means the
// email matched no account. The submitted email and password are never
// stored: Reason says why a login failed.
type AuthEvent struct {
	Action        string
	AssociationID int64
	UserID        int64
	Reason        string // "bad_credentials", "unknown_association", "" on success
	RequestID     string
	IP            string
	UserAgent     string
}

// AuthStore is the OLTP side of the login flow.
type AuthStore interface {
	// AssociationIDByCode resolves an association code (AS001) to its id
	// before any tenant context exists. It returns 0 and no error when no
	// association with that code may sign in.
	AssociationIDByCode(ctx context.Context, code string) (int64, error)
	// RecordAuthEvent writes an audit_logs row and, on a successful login,
	// stamps users.last_login_at. Platform events need the app_platform pool
	// and return ErrPlatformAuditUnavailable without it.
	RecordAuthEvent(ctx context.Context, ev AuthEvent) error
}

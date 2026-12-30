package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/httpx"
	"github.com/altamkeen/myco/internal/orm"
)

const (
	// SessionCookieName holds the opaque Redis session id for web logins.
	SessionCookieName = "myco_session"
	// DefaultSessionTTL is the sliding session lifetime.
	DefaultSessionTTL = 24 * time.Hour
)

// Option configures an Authenticator.
type Option func(*Authenticator)

// WithPrefix sets the Redis key prefix (config.Redis.Prefix).
func WithPrefix(prefix string) Option {
	return func(a *Authenticator) { a.prefix = prefix }
}

// WithCookieSecure sets the Secure flag of the session cookie
// (config.App.CookieSecure: true everywhere except APP_ENV=local).
func WithCookieSecure(secure bool) Option {
	return func(a *Authenticator) { a.cookieSecure = secure }
}

// WithSessionTTL overrides the session lifetime.
func WithSessionTTL(d time.Duration) Option {
	return func(a *Authenticator) {
		if d > 0 {
			a.sessionTTL = d
		}
	}
}

// Authenticator resolves principals from bearer tokens (Sanctum-style) or
// Redis-backed web sessions, and guards routes with Laravel-style middleware.
type Authenticator struct {
	db         orm.Executor
	rdb        *redis.Client
	prefix     string
	sessionTTL time.Duration
	// cookieSecure marks the session cookie Secure (config.App.CookieSecure).
	cookieSecure bool
}

// New builds an Authenticator over the OLTP executor and Redis.
func New(db orm.Executor, rdb *redis.Client, opts ...Option) *Authenticator {
	a := &Authenticator{
		db:           db,
		rdb:          rdb,
		prefix:       "myco:",
		sessionTTL:   DefaultSessionTTL,
		cookieSecure: true,
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// AuthenticateToken resolves a plaintext bearer token to a Principal.
func (a *Authenticator) AuthenticateToken(ctx context.Context, plain string) (Principal, error) {
	if !IsTokenFormat(plain) {
		return Principal{}, apperr.Unauthorized("")
	}
	hash := HashToken(plain)
	const q = `
SELECT u.id, COALESCE(u.association_id, 0), u.scope, u.name, u.email, u.role, u.locale,
       array_to_string(t.abilities, ',')
FROM personal_access_tokens t
JOIN users u ON u.id = t.user_id AND u.deleted_at IS NULL
WHERE t.token_hash = $1
  AND (t.expires_at IS NULL OR t.expires_at > now())`
	var p Principal
	var abilities string
	err := a.db.QueryRowContext(ctx, q, hash).Scan(
		&p.UserID, &p.AssociationID, &p.Scope, &p.Name, &p.Email, &p.Role, &p.Locale, &abilities)
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, apperr.Unauthorized("Invalid or expired token.")
	}
	if err != nil {
		return Principal{}, fmt.Errorf("auth: lookup token: %w", err)
	}
	p.Abilities = splitCSV(abilities)
	// Best-effort throttled usage timestamp; failures must not block requests.
	_, _ = a.db.ExecContext(ctx,
		`UPDATE personal_access_tokens SET last_used_at = now()
		 WHERE token_hash = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, hash)
	return p, nil
}

// AuthenticatePassword verifies an email/password pair for the web login flow
// and returns a session-ready principal. Pass associationID 0 for a platform
// operator login, or the association id whose login page issued the request.
// The lookup goes through the SECURITY DEFINER auth_find_user() function so
// authentication itself is not blocked by fail-closed RLS.
func (a *Authenticator) AuthenticatePassword(ctx context.Context, associationID int64, email, password string) (Principal, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var assoc any
	if associationID > 0 {
		assoc = associationID
	}
	const q = `
SELECT f.user_id, COALESCE(f.user_association_id, 0), f.user_scope, f.user_role, f.user_password_hash
FROM auth_find_user($1::bigint, $2::citext) f`
	var (
		p    Principal
		hash string
	)
	err := a.db.QueryRowContext(ctx, q, assoc, email).Scan(&p.UserID, &p.AssociationID, &p.Scope, &p.Role, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		// Spend the same argon2id work as a real check so the response time
		// does not reveal whether the email exists.
		BurnPasswordCheck(password)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, apperr.Unauthorized("Invalid email or password.")
	}
	if err != nil {
		return Principal{}, fmt.Errorf("auth: lookup user: %w", err)
	}
	ok, err := VerifyPassword(hash, password)
	if err != nil {
		return Principal{}, fmt.Errorf("auth: verify password: %w", err)
	}
	if !ok {
		return Principal{}, apperr.Unauthorized("Invalid email or password.")
	}
	p.Email = email
	p.Abilities = []string{"*"}
	// Profile fields are best-effort: under fail-closed RLS the users row may
	// be invisible during login, in which case the email stands in for the
	// display name and the caller defaults the locale.
	err = a.db.QueryRowContext(ctx, `SELECT name, locale FROM users WHERE id = $1`, p.UserID).Scan(&p.Name, &p.Locale)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Principal{}, fmt.Errorf("auth: load user profile: %w", err)
	}
	if p.Name == "" {
		p.Name = email
	}
	return p, nil
}

// CreateSession stores p in Redis and returns the opaque session id.
func (a *Authenticator) CreateSession(ctx context.Context, p Principal) (string, error) {
	if a.rdb == nil {
		return "", errors.New("auth: redis is not configured")
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("auth: generate session id: %w", err)
	}
	sid := hex.EncodeToString(b[:])
	payload, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("auth: marshal principal: %w", err)
	}
	if err := a.rdb.Set(ctx, a.sessionKey(sid), payload, a.sessionTTL).Err(); err != nil {
		return "", fmt.Errorf("auth: store session: %w", err)
	}
	return sid, nil
}

// SessionPrincipal loads the principal for a session id and slides the TTL.
func (a *Authenticator) SessionPrincipal(ctx context.Context, sid string) (Principal, error) {
	if a.rdb == nil || sid == "" {
		return Principal{}, apperr.Unauthorized("")
	}
	key := a.sessionKey(sid)
	data, err := a.rdb.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return Principal{}, apperr.Unauthorized("Session expired.")
	}
	if err != nil {
		return Principal{}, fmt.Errorf("auth: load session: %w", err)
	}
	var p Principal
	if err := json.Unmarshal(data, &p); err != nil {
		return Principal{}, fmt.Errorf("auth: decode session: %w", err)
	}
	_ = a.rdb.Expire(ctx, key, a.sessionTTL).Err()
	return p, nil
}

// DestroySession removes a session from Redis.
func (a *Authenticator) DestroySession(ctx context.Context, sid string) error {
	if a.rdb == nil || sid == "" {
		return nil
	}
	if err := a.rdb.Del(ctx, a.sessionKey(sid)).Err(); err != nil {
		return fmt.Errorf("auth: destroy session: %w", err)
	}
	return nil
}

func (a *Authenticator) sessionKey(sid string) string { return a.prefix + "sess:" + sid }

// SetSessionCookie writes the session cookie on the response. The cookie is
// HttpOnly and SameSite=Lax, and Secure unless WithCookieSecure(false) was
// given (local HTTP only; production always serves HTTPS).
func (a *Authenticator) SetSessionCookie(w http.ResponseWriter, sid string) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: HttpOnly+SameSite set; Secure is on unless WithCookieSecure(false) for local HTTP
		Name:     SessionCookieName,
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(a.sessionTTL),
	})
}

// ClearSessionCookie expires the session cookie.
func (a *Authenticator) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: HttpOnly+SameSite set; Secure is on unless WithCookieSecure(false) for local HTTP
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// SessionID reads the session cookie value from the request.
func SessionID(r *http.Request) string {
	c, err := r.Cookie(SessionCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// principalFromRequest attempts bearer token first, then the session cookie.
func (a *Authenticator) principalFromRequest(r *http.Request) (Principal, error) {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return a.AuthenticateToken(r.Context(), strings.TrimSpace(strings.TrimPrefix(h, "Bearer ")))
	}
	if sid := SessionID(r); sid != "" {
		return a.SessionPrincipal(r.Context(), sid)
	}
	return Principal{}, apperr.Unauthorized("")
}

// RequireAuth returns API middleware that requires a valid bearer token or
// web session and answers 401 otherwise.
func (a *Authenticator) RequireAuth() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, err := a.principalFromRequest(r)
			if err != nil {
				httpx.Error(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}

// RequireWebAuth is RequireAuth for browser routes: unauthenticated requests
// are redirected to loginPath (Laravel's auth middleware behaviour).
func (a *Authenticator) RequireWebAuth(loginPath string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, err := a.principalFromRequest(r)
			if err != nil {
				http.Redirect(w, r, loginPath, http.StatusFound)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}

// Identify attaches the principal when present but never rejects a request.
func (a *Authenticator) Identify() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, err := a.principalFromRequest(r); err == nil {
				r = r.WithContext(WithPrincipal(r.Context(), p))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAbility guards a route behind an ability check on the principal.
func RequireAbility(ability string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := FromContext(r.Context())
			if !ok {
				httpx.Error(w, r, apperr.Unauthorized(""))
				return
			}
			if !p.Can(ability) {
				httpx.Error(w, r, apperr.Forbidden(""))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

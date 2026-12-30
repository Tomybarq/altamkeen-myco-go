// Package session serves the web sign-in and sign-out pages (ADR-0006). The
// tenant of every later request comes from the session this package creates,
// never from the URL.
package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/a-h/templ"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/auth"
	"github.com/altamkeen/myco/internal/framework/httpx"
	"github.com/altamkeen/myco/resources/views"
)

// Authenticator is the subset of auth.Authenticator the pages need.
type Authenticator interface {
	AuthenticatePassword(ctx context.Context, associationID int64, email, password string) (auth.Principal, error)
	CreateSession(ctx context.Context, p auth.Principal) (string, error)
	SessionPrincipal(ctx context.Context, sid string) (auth.Principal, error)
	DestroySession(ctx context.Context, sid string) error
	SetSessionCookie(w http.ResponseWriter, sid string)
	ClearSessionCookie(w http.ResponseWriter)
}

// Renderer is the subset of view.Renderer the pages need.
type Renderer interface {
	Render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error
	Error(w http.ResponseWriter, r *http.Request, err error)
}

// Handlers serves GET/POST /login and POST /logout.
type Handlers struct {
	Auth  Authenticator
	Store contracts.AuthStore
	View  Renderer
	Log   *slog.Logger
	// Home returns where a signed-in principal lands (default HomePath).
	Home func(auth.Principal) string
}

const (
	maxEmail    = 254
	maxPassword = 1024 // bounds the argon2id input
	maxCode     = 10   // associations.code is ^[A-Z0-9]{2,10}$
	msgBadLogin = "بيانات الدخول غير صحيحة."
	msgMissing  = "أدخل البريد الإلكتروني وكلمة المرور."
)

// HomePath is the landing page: the platform dashboard for operators, the
// own association's dashboard for association users.
func HomePath(p auth.Principal) string {
	if p.IsPlatform() {
		return "/platform/dashboard"
	}
	return fmt.Sprintf("/associations/%d/dashboard", p.AssociationID)
}

// Form handles GET /login; a signed-in user goes straight home.
func (h *Handlers) Form(w http.ResponseWriter, r *http.Request) {
	if sid := auth.SessionID(r); sid != "" {
		if p, err := h.Auth.SessionPrincipal(r.Context(), sid); err == nil {
			http.Redirect(w, r, h.home(p), http.StatusSeeOther) //nolint:gosec // G710: target is built from the session principal, not request input
			return
		}
	}
	h.render(w, r, http.StatusOK, views.LoginPage{})
}

// Login handles POST /login (CSRF-checked and rate limited by the router).
// Every failure answers the same message and takes the same argon2id time.
func (h *Handlers) Login(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		h.render(w, r, http.StatusBadRequest, views.LoginPage{Error: msgMissing})
		return
	}
	code := strings.ToUpper(strings.TrimSpace(r.PostForm.Get("association")))
	email := strings.TrimSpace(r.PostForm.Get("email"))
	password := r.PostForm.Get("password")
	page := views.LoginPage{Association: code, Email: email}
	if email == "" || password == "" || len(email) > maxEmail || len(password) > maxPassword || len(code) > maxCode {
		page.Error = msgMissing
		h.render(w, r, http.StatusUnprocessableEntity, page)
		return
	}
	ev := contracts.AuthEvent{RequestID: httpx.RequestID(ctx), IP: remoteIP(r), UserAgent: r.UserAgent()}
	if code != "" {
		id, err := h.Store.AssociationIDByCode(ctx, code)
		if err != nil {
			h.View.Error(w, r, err)
			return
		}
		if id == 0 {
			// No tenant, so no audit row is possible (RLS): log it instead.
			auth.BurnPasswordCheck(password)
			h.log().InfoContext(ctx, "login failed", slog.String("reason", "unknown_association"), slog.String("ip", ev.IP))
			h.reject(w, r, page)
			return
		}
		ev.AssociationID = id
	}
	p, err := h.Auth.AuthenticatePassword(ctx, ev.AssociationID, email, password)
	if err == nil && !belongs(p, ev.AssociationID) {
		err = apperr.Unauthorized("")
	}
	if err != nil {
		if apperr.Status(err) != http.StatusUnauthorized {
			h.View.Error(w, r, err)
			return
		}
		ev.Action, ev.Reason = contracts.AuditLoginFailed, "bad_credentials"
		h.audit(ctx, ev)
		h.reject(w, r, page)
		return
	}
	// A fresh session id on every login: no session fixation.
	if old := auth.SessionID(r); old != "" {
		_ = h.Auth.DestroySession(ctx, old)
	}
	sid, err := h.Auth.CreateSession(ctx, p)
	if err != nil {
		h.View.Error(w, r, err)
		return
	}
	h.Auth.SetSessionCookie(w, sid)
	ev.Action, ev.UserID = contracts.AuditLoginSucceeded, p.UserID
	h.audit(ctx, ev)
	http.Redirect(w, r, h.home(p), http.StatusSeeOther) //nolint:gosec // G710: target is built from the session principal, not request input
}

// Logout handles POST /logout (CSRF-checked); it is safe without a session.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if sid := auth.SessionID(r); sid != "" {
		if p, err := h.Auth.SessionPrincipal(ctx, sid); err == nil {
			h.audit(ctx, contracts.AuthEvent{
				Action: contracts.AuditLogout, AssociationID: p.AssociationID, UserID: p.UserID,
				RequestID: httpx.RequestID(ctx), IP: remoteIP(r), UserAgent: r.UserAgent(),
			})
		}
		if err := h.Auth.DestroySession(ctx, sid); err != nil {
			h.log().WarnContext(ctx, "logout: destroy session failed", slog.String("error", err.Error()))
		}
	}
	h.Auth.ClearSessionCookie(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// belongs is defence in depth on top of auth_find_user(): the account must
// be a platform account for a platform login, or belong to the association
// the form named.
func belongs(p auth.Principal, assoc int64) bool {
	if assoc == 0 {
		return p.IsPlatform()
	}
	return p.Scope == auth.ScopeAssociation && p.AssociationID == assoc
}

func (h *Handlers) reject(w http.ResponseWriter, r *http.Request, page views.LoginPage) {
	page.Error = msgBadLogin
	h.render(w, r, http.StatusUnprocessableEntity, page)
}

// audit records ev; a failed write is logged and never blocks the user.
func (h *Handlers) audit(ctx context.Context, ev contracts.AuthEvent) {
	err := h.Store.RecordAuthEvent(ctx, ev)
	switch {
	case err == nil:
	case errors.Is(err, contracts.ErrPlatformAuditUnavailable):
		h.log().InfoContext(ctx, "auth event (platform audit pool not configured)",
			slog.String("action", ev.Action), slog.Int64("user", ev.UserID), slog.String("reason", ev.Reason), slog.String("ip", ev.IP))
	default:
		h.log().ErrorContext(ctx, "auth audit write failed",
			slog.String("action", ev.Action), slog.Int64("association", ev.AssociationID), slog.String("error", err.Error()))
	}
}

func (h *Handlers) render(w http.ResponseWriter, r *http.Request, status int, page views.LoginPage) {
	if err := h.View.Render(w, r, status, views.Login(page)); err != nil {
		h.View.Error(w, r, err)
	}
}

func (h *Handlers) home(p auth.Principal) string {
	if h.Home != nil {
		return h.Home(p)
	}
	return HomePath(p)
}

func (h *Handlers) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

// remoteIP is the TCP peer address recorded in the audit log. Proxy headers
// are not trusted here: behind a load balancer set the real client address
// at the proxy layer before relying on it.
func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

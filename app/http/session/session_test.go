package session

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/altamkeen/myco/app/contracts"
	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/auth"
)

type fakeAuth struct {
	users     map[string]auth.Principal // "<assoc>|<email>", password "secret"
	sessions  map[string]auth.Principal
	destroyed []string
	n         int
}

func (f *fakeAuth) AuthenticatePassword(_ context.Context, assoc int64, email, pw string) (auth.Principal, error) {
	p, ok := f.users[fmt.Sprintf("%d|%s", assoc, email)]
	if !ok || pw != "secret" {
		return auth.Principal{}, apperr.Unauthorized("")
	}
	return p, nil
}

func (f *fakeAuth) CreateSession(_ context.Context, p auth.Principal) (string, error) {
	f.n++
	sid := fmt.Sprintf("sid%d", f.n)
	f.sessions[sid] = p
	return sid, nil
}

func (f *fakeAuth) SessionPrincipal(_ context.Context, sid string) (auth.Principal, error) {
	if p, ok := f.sessions[sid]; ok {
		return p, nil
	}
	return auth.Principal{}, apperr.Unauthorized("")
}

func (f *fakeAuth) DestroySession(_ context.Context, sid string) error {
	delete(f.sessions, sid)
	f.destroyed = append(f.destroyed, sid)
	return nil
}

func (f *fakeAuth) SetSessionCookie(w http.ResponseWriter, sid string) {
	http.SetCookie(w, &http.Cookie{Name: auth.SessionCookieName, Value: sid}) //nolint:gosec // test-only cookie
}

func (f *fakeAuth) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: auth.SessionCookieName, MaxAge: -1}) //nolint:gosec // test-only cookie
}

type fakeStore struct {
	codes  map[string]int64
	events []contracts.AuthEvent
}

func (s *fakeStore) AssociationIDByCode(_ context.Context, code string) (int64, error) {
	return s.codes[code], nil
}

func (s *fakeStore) RecordAuthEvent(_ context.Context, ev contracts.AuthEvent) error {
	s.events = append(s.events, ev)
	return nil
}

type fakeView struct{}

func (fakeView) Render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error {
	w.WriteHeader(status)
	return c.Render(r.Context(), w)
}

func (fakeView) Error(w http.ResponseWriter, _ *http.Request, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func setup() (*Handlers, *fakeAuth, *fakeStore) {
	fa := &fakeAuth{
		users: map[string]auth.Principal{
			"7|admin@as001.org": {UserID: 11, Scope: auth.ScopeAssociation, AssociationID: 7, Role: "assoc_admin"},
			"0|op@tamkeen.sa":   {UserID: 1, Scope: auth.ScopePlatform, Role: "platform_staff"},
			"0|stray@x.org":     {UserID: 12, Scope: auth.ScopeAssociation, AssociationID: 9, Role: "assoc_admin"},
		},
		sessions: map[string]auth.Principal{},
	}
	fs := &fakeStore{codes: map[string]int64{"AS001": 7}}
	return &Handlers{Auth: fa, Store: fs, View: fakeView{}}, fa, fs
}

func post(h http.HandlerFunc, path string, form url.Values, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie}) //nolint:gosec // test-only cookie
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func sessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	for _, c := range res.Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	return nil
}

func TestLoginAssociationUser(t *testing.T) {
	h, fa, fs := setup()
	rec := post(h.Login, "/login", url.Values{"association": {" as001 "}, "email": {"admin@as001.org"}, "password": {"secret"}}, "old")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/associations/7/dashboard" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if c := sessionCookie(rec); c == nil || c.Value != "sid1" {
		t.Fatalf("session cookie = %+v", c)
	}
	if len(fa.destroyed) != 1 || fa.destroyed[0] != "old" {
		t.Fatalf("old session not destroyed: %v", fa.destroyed)
	}
	if len(fs.events) != 1 {
		t.Fatalf("events = %+v", fs.events)
	}
	ev := fs.events[0]
	if ev.Action != contracts.AuditLoginSucceeded || ev.UserID != 11 || ev.AssociationID != 7 || ev.IP != "192.0.2.1" || ev.Reason != "" {
		t.Fatalf("event = %+v", ev)
	}
}

func TestLoginPlatformOperator(t *testing.T) {
	h, _, fs := setup()
	rec := post(h.Login, "/login", url.Values{"email": {"op@tamkeen.sa"}, "password": {"secret"}}, "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/platform/dashboard" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(fs.events) != 1 || fs.events[0].AssociationID != 0 || fs.events[0].UserID != 1 {
		t.Fatalf("events = %+v", fs.events)
	}
}

func TestLoginFailures(t *testing.T) {
	cases := []struct {
		name       string
		form       url.Values
		wantMsg    string
		wantEvents int
	}{
		{"wrong password", url.Values{"association": {"AS001"}, "email": {"admin@as001.org"}, "password": {"nope"}}, msgBadLogin, 1},
		{"unknown email", url.Values{"association": {"AS001"}, "email": {"ghost@as001.org"}, "password": {"secret"}}, msgBadLogin, 1},
		{"unknown association", url.Values{"association": {"ZZ9"}, "email": {"admin@as001.org"}, "password": {"secret"}}, msgBadLogin, 0},
		{"association user on platform login", url.Values{"email": {"stray@x.org"}, "password": {"secret"}}, msgBadLogin, 1},
		{"missing password", url.Values{"email": {"admin@as001.org"}}, msgMissing, 0},
		{"code too long", url.Values{"association": {"ABCDEFGHIJK"}, "email": {"a@b.c"}, "password": {"x"}}, msgMissing, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, fa, fs := setup()
			rec := post(h.Login, "/login", tc.form, "")
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), tc.wantMsg) {
				t.Fatalf("body lacks %q", tc.wantMsg)
			}
			if strings.Contains(rec.Body.String(), "secret") {
				t.Fatal("password echoed back")
			}
			if sessionCookie(rec) != nil || len(fa.sessions) != 0 {
				t.Fatal("failed login created a session")
			}
			if len(fs.events) != tc.wantEvents {
				t.Fatalf("events = %+v", fs.events)
			}
			for _, ev := range fs.events {
				if ev.Action != contracts.AuditLoginFailed || ev.Reason != "bad_credentials" || ev.UserID != 0 {
					t.Fatalf("event = %+v", ev)
				}
			}
		})
	}
}

func TestLogout(t *testing.T) {
	h, fa, fs := setup()
	fa.sessions["sid9"] = auth.Principal{UserID: 11, Scope: auth.ScopeAssociation, AssociationID: 7}
	rec := post(h.Logout, "/logout", nil, "sid9")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, ok := fa.sessions["sid9"]; ok {
		t.Fatal("session still in the store")
	}
	if c := sessionCookie(rec); c == nil || c.MaxAge >= 0 {
		t.Fatalf("cookie not cleared: %+v", c)
	}
	if len(fs.events) != 1 || fs.events[0].Action != contracts.AuditLogout || fs.events[0].AssociationID != 7 {
		t.Fatalf("events = %+v", fs.events)
	}
	// Without a session it still answers the redirect and records nothing.
	h2, _, fs2 := setup()
	if rec := post(h2.Logout, "/logout", nil, ""); rec.Code != http.StatusSeeOther || len(fs2.events) != 0 {
		t.Fatalf("anonymous logout: %d %+v", rec.Code, fs2.events)
	}
}

func TestFormRedirectsWhenSignedIn(t *testing.T) {
	h, fa, _ := setup()
	fa.sessions["sid5"] = auth.Principal{UserID: 1, Scope: auth.ScopePlatform}
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "sid5"}) //nolint:gosec // test-only cookie
	rec := httptest.NewRecorder()
	h.Form(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/platform/dashboard" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = httptest.NewRecorder()
	h.Form(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `name="password"`) {
		t.Fatalf("form: %d", rec.Code)
	}
}

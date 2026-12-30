package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func guarded(t *testing.T, mw func(http.Handler) http.Handler, p *Principal, method, assoc string) int {
	t.Helper()
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	req := httptest.NewRequest(method, "/associations/"+assoc+"/bonds", nil)
	if p != nil {
		req = req.WithContext(WithPrincipal(req.Context(), *p))
	}
	rec := httptest.NewRecorder()
	mw(ok).ServeHTTP(rec, req)
	return rec.Code
}

func TestRequireAssociation(t *testing.T) {
	var url string
	mw := RequireAssociation(func(*http.Request) string { return url })
	admin := &Principal{UserID: 1, Scope: ScopeAssociation, AssociationID: 7, Role: "assoc_admin"}
	viewer := &Principal{UserID: 2, Scope: ScopeAssociation, AssociationID: 7, Role: RoleAssocViewer}
	op := &Principal{UserID: 3, Scope: ScopePlatform, Role: "platform_staff"}
	cases := []struct {
		name   string
		p      *Principal
		method string
		assoc  string
		want   int
	}{
		{"no session", nil, http.MethodGet, "7", http.StatusUnauthorized},
		{"own association read", admin, http.MethodGet, "7", http.StatusNoContent},
		{"own association write", admin, http.MethodPost, "7", http.StatusNoContent},
		{"other association read", admin, http.MethodGet, "8", http.StatusNotFound},
		{"other association write", admin, http.MethodPost, "8", http.StatusNotFound},
		{"bad id", admin, http.MethodGet, "x", http.StatusNotFound},
		{"zero id", admin, http.MethodGet, "0", http.StatusNotFound},
		{"viewer read", viewer, http.MethodGet, "7", http.StatusNoContent},
		{"viewer write", viewer, http.MethodPost, "7", http.StatusForbidden},
		{"operator read any", op, http.MethodGet, "8", http.StatusNoContent},
		{"operator write", op, http.MethodPost, "8", http.StatusForbidden},
		{"scope missing", &Principal{UserID: 4, AssociationID: 7}, http.MethodGet, "7", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url = tc.assoc
			if got := guarded(t, mw, tc.p, tc.method, tc.assoc); got != tc.want {
				t.Fatalf("status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRequirePlatform(t *testing.T) {
	mw := RequirePlatform()
	if got := guarded(t, mw, nil, http.MethodGet, "1"); got != http.StatusUnauthorized {
		t.Fatalf("no session: %d", got)
	}
	assoc := &Principal{UserID: 1, Scope: ScopeAssociation, AssociationID: 1, Role: "assoc_owner"}
	if got := guarded(t, mw, assoc, http.MethodGet, "1"); got != http.StatusForbidden {
		t.Fatalf("association user: %d", got)
	}
	op := &Principal{UserID: 2, Scope: ScopePlatform, Role: "super_admin"}
	if got := guarded(t, mw, op, http.MethodGet, "1"); got != http.StatusNoContent {
		t.Fatalf("operator: %d", got)
	}
}

func TestCookieSecureOption(t *testing.T) {
	for _, secure := range []bool{true, false} {
		a := New(nil, nil, WithCookieSecure(secure))
		rec := httptest.NewRecorder()
		a.SetSessionCookie(rec, "sid")
		res := rec.Result()
		_ = res.Body.Close()
		c := res.Cookies()
		if len(c) != 1 || c[0].Secure != secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteLaxMode {
			t.Fatalf("secure=%v: cookie %+v", secure, c)
		}
	}
	if d := New(nil, nil); !d.cookieSecure {
		t.Fatal("cookie must be Secure by default")
	}
}

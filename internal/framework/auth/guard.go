package auth

import (
	"net/http"
	"strconv"

	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/httpx"
)

// RoleAssocViewer is the read-only association role (users_role_ck in 0004).
const RoleAssocViewer = "assoc_viewer"

// RequireAssociation guards /associations/{association}/... routes and must
// run after RequireWebAuth or RequireAuth. The tenant comes from the session,
// never from the URL (ADR-0006):
//
//   - an association user may only reach its own association; any other id
//     answers 404 so foreign ids are neither confirmed nor denied;
//   - assoc_viewer may read but not write (403 on unsafe methods);
//   - a platform operator may read any association but never writes through
//     these routes: operator writes go through the audited app_platform pool.
//
// Row-Level Security stays the second line of defence underneath.
func RequireAssociation(param func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := FromContext(r.Context())
			if !ok {
				httpx.Error(w, r, apperr.Unauthorized(""))
				return
			}
			id, err := strconv.ParseInt(param(r), 10, 64)
			if err != nil || id <= 0 {
				httpx.Error(w, r, apperr.NotFound(""))
				return
			}
			if err := associationAccess(p, id, r.Method); err != nil {
				httpx.Error(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// associationAccess decides whether p may use association id with method.
func associationAccess(p Principal, id int64, method string) error {
	switch {
	case p.IsPlatform():
		if !isReadMethod(method) {
			return apperr.Forbidden("Platform operators cannot change association data from these pages.")
		}
		return nil
	case p.Scope != ScopeAssociation || p.AssociationID != id:
		return apperr.NotFound("")
	case p.Role == RoleAssocViewer && !isReadMethod(method):
		return apperr.Forbidden("Your role is read-only.")
	}
	return nil
}

// RequirePlatform guards Bayt Al-Tamkeen operator routes; it must run after
// RequireWebAuth or RequireAuth.
func RequirePlatform() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := FromContext(r.Context())
			if !ok {
				httpx.Error(w, r, apperr.Unauthorized(""))
				return
			}
			if !p.IsPlatform() {
				httpx.Error(w, r, apperr.Forbidden(""))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isReadMethod(m string) bool { return m == http.MethodGet || m == http.MethodHead }

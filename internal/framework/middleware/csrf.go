package middleware

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/altamkeen/myco/internal/framework/httpx"
)

const (
	// CSRFCookieName is the double-submit cookie holding the anti-forgery token.
	CSRFCookieName = "myco_csrf"
	// CSRFHeaderName carries the token for fetch/XHR form submissions.
	CSRFHeaderName = "X-CSRF-Token"
	// CSRFFormField is the hidden input name in templ forms.
	CSRFFormField = "_token"
	// csrfTokenBytes is the entropy of the token (256 bits, hex encoded).
	csrfTokenBytes = 32
)

type csrfKey struct{}

// CSRFToken returns the current request's anti-forgery token. Templates embed
// it in hidden inputs; it is always present on safe requests because the
// CSRF middleware issues the cookie before rendering.
func CSRFToken(ctx context.Context) string {
	tok, _ := ctx.Value(csrfKey{}).(string)
	return tok
}

// WithCSRFToken stores the token in ctx.
func WithCSRFToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, csrfKey{}, token)
}

// CSRF implements Laravel-style double-submit-cookie protection for web forms.
// Safe methods (GET/HEAD/OPTIONS/TRACE) receive a token cookie and a context
// token; mutating methods must echo the token in X-CSRF-Token or _token.
// Cookies are HttpOnly and SameSite=Lax; the Secure attribute follows
// COOKIE_SECURE (true unless APP_ENV=local), which is false locally because
// the preview server is served over plain HTTP.
func CSRF(secure bool) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := ""
			if c, err := r.Cookie(CSRFCookieName); err == nil && isHexToken(c.Value) {
				token = c.Value
			}
			if isSafeMethod(r.Method) {
				if token == "" {
					token = newCSRFToken()
					//nolint:gosec // G124: Secure defaults to true; it is cleared below only for plain-HTTP local previews.
					cookie := &http.Cookie{
						Name:     CSRFCookieName,
						Value:    token,
						Path:     "/",
						HttpOnly: true,
						Secure:   true,
						SameSite: http.SameSiteLaxMode,
					}
					if !secure {
						// Local preview over plain HTTP only (COOKIE_SECURE=false
						// or APP_ENV=local); production keeps Secure on.
						cookie.Secure = false
					}
					http.SetCookie(w, cookie)
				}
				next.ServeHTTP(w, r.WithContext(WithCSRFToken(r.Context(), token)))
				return
			}

			provided := r.Header.Get(CSRFHeaderName)
			if provided == "" {
				// ParseForm reads the URL query and, for form-encoded bodies,
				// the body itself. net/http caches the result for handlers.
				_ = r.ParseForm()
				provided = r.PostFormValue(CSRFFormField)
			}
			if token == "" || provided == "" || subtle.ConstantTimeCompare([]byte(token), []byte(provided)) != 1 {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(statusPageExpired)
				_ = writeCSRFError(w, r)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithCSRFToken(r.Context(), token)))
		})
	}
}

// statusPageExpired is Laravel's 419 "Page Expired" status code.
const statusPageExpired = 419

func writeCSRFError(w http.ResponseWriter, r *http.Request) error {
	// Written manually: 419 is not part of the apperr kind table.
	_, err := w.Write([]byte(`{"data":null,"errors":{"code":"csrf_token_mismatch","message":"CSRF token mismatch."},"meta":{"request_id":"` + httpx.RequestID(r.Context()) + `"}}` + "\n"))
	return err
}

func isSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	}
	return false
}

func newCSRFToken() string {
	var b [csrfTokenBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

func isHexToken(s string) bool {
	if len(s) != csrfTokenBytes*2 {
		return false
	}
	for _, c := range strings.ToLower(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

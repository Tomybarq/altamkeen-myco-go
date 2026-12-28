package httpx

import (
	"context"
	"net/http"

	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/container"
)

// Action builds an http.HandlerFunc that resolves the controller from the
// container per request (Laravel-style method injection) and funnels returned
// errors into the typed error envelope.
//
//	router.Get("/orders", httpx.Action(c, (*OrderController).Index))
func Action[C any](c *container.Container, fn func(*C, http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctrl, err := container.Make[C](c)
		if err != nil {
			Error(w, r, apperr.Internal(err))
			return
		}
		if err := fn(&ctrl, w, r); err != nil {
			errorWriter(w, r, err)
		}
	}
}

// WebAction is Action for handlers returning a rendered view; on error the
// central error handler decides between JSON and HTML.
func WebAction[C any](c *container.Container, fn func(*C, http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return Action(c, fn)
}

// Param returns a named URL parameter (chi route params are stored in ctx).
func Param(r *http.Request, name string) string {
	return paramFn(r, name)
}

// paramFn is swapped by the router package at init time to avoid an import
// cycle between httpx and router.
var paramFn = func(*http.Request, string) string { return "" }

// SetParamFunc wires chi's URLParam into httpx. Called from package router.
func SetParamFunc(fn func(*http.Request, string) string) {
	if fn != nil {
		paramFn = fn
	}
}

// WithUserID is a tiny helper for audit logging; the auth package owns the
// real principal type.
type userKey struct{}

// WithPrincipal stores an opaque principal value (set by auth middleware).
func WithPrincipal(ctx context.Context, p any) context.Context {
	return context.WithValue(ctx, userKey{}, p)
}

// Principal returns the opaque principal stored by auth middleware.
func Principal(ctx context.Context) (any, bool) {
	p := ctx.Value(userKey{})
	return p, p != nil
}

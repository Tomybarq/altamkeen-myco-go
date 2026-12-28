// Package router is a thin Laravel-flavoured layer over chi v5: named routes,
// route groups with middleware stacks, URL generation by name and route model
// binding. It keeps chi's net/http compatibility, so every handler and
// middleware remains a standard http.Handler.
package router

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/altamkeen/myco/internal/framework/httpx"
)

func init() {
	// chi stores URL params in the request context; expose them through httpx.
	httpx.SetParamFunc(chi.URLParam)
}

// Middleware is the standard net/http middleware shape.
type Middleware func(http.Handler) http.Handler

// RouteInfo is one row of `goisan route:list`.
type RouteInfo struct {
	Method  string
	Pattern string
	Name    string
}

// Router wraps chi.Mux with named routes and groups.
type Router struct {
	mux   *chi.Mux
	mu    sync.RWMutex
	names map[string]routeEntry // name -> method + pattern
	byKey map[string]string     // "METHOD pattern" -> name
}

type routeEntry struct {
	method  string
	pattern string
}

// New returns a Router with no middleware installed. Global middleware
// (request ID, logging, recovery, ...) is added by the application with Use.
func New() *Router {
	return &Router{
		mux:   chi.NewRouter(),
		names: make(map[string]routeEntry),
		byKey: make(map[string]string),
	}
}

// Use appends global middleware.
func (r *Router) Use(mw ...Middleware) {
	for _, m := range mw {
		r.mux.Use(m)
	}
}

// ServeHTTP implements http.Handler.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mux.ServeHTTP(w, req)
}

// Mount attaches a child http.Handler at pattern.
func (r *Router) Mount(pattern string, h http.Handler) {
	r.mux.Mount(pattern, h)
}

// Group creates a route group sharing a prefix, middleware and name prefix.
func (r *Router) Group(prefix string, fn func(g *Group)) {
	g := &Group{r: r, prefix: strings.TrimSuffix(prefix, "/")}
	fn(g)
}

// Group is a set of routes sharing prefix, middleware and a name prefix.
type Group struct {
	r          *Router
	prefix     string
	namePrefix string
	mws        []Middleware
}

// Use appends group middleware. Must be called before registering routes.
func (g *Group) Use(mw ...Middleware) {
	g.mws = append(g.mws, mw...)
}

// Named returns a copy of the group whose routes get an automatic name prefix
// ("orders." + "index" → "orders.index").
func (g *Group) Named(prefix string) *Group {
	cp := *g
	cp.mws = append([]Middleware(nil), g.mws...)
	cp.namePrefix = prefix
	return &cp
}
func (g *Group) route(method, pattern, name string, h http.Handler, extra ...Middleware) *Route {
	full := g.prefix + pattern
	handler := h
	// Apply middleware in reverse so the first listed runs first.
	chain := append(append([]Middleware(nil), g.mws...), extra...)
	for i := len(chain) - 1; i >= 0; i-- {
		handler = chain[i](handler)
	}
	g.r.mux.Method(method, full, handler)
	rt := &Route{r: g.r, method: method, pattern: full, ownName: name}
	if name != "" {
		rt.Name(g.autoName(name))
	}
	return rt
}

func (g *Group) autoName(n string) string {
	if g.namePrefix != "" && !strings.HasPrefix(n, g.namePrefix) {
		return g.namePrefix + n
	}
	return n
}

// HTTP method helpers.
func (g *Group) Get(pattern string, h http.Handler, mw ...Middleware) *Route {
	return g.route(http.MethodGet, pattern, "", h, mw...)
}
func (g *Group) Post(pattern string, h http.Handler, mw ...Middleware) *Route {
	return g.route(http.MethodPost, pattern, "", h, mw...)
}
func (g *Group) Put(pattern string, h http.Handler, mw ...Middleware) *Route {
	return g.route(http.MethodPut, pattern, "", h, mw...)
}
func (g *Group) Patch(pattern string, h http.Handler, mw ...Middleware) *Route {
	return g.route(http.MethodPatch, pattern, "", h, mw...)
}
func (g *Group) Delete(pattern string, h http.Handler, mw ...Middleware) *Route {
	return g.route(http.MethodDelete, pattern, "", h, mw...)
}
func (g *Group) Head(pattern string, h http.Handler, mw ...Middleware) *Route {
	return g.route(http.MethodHead, pattern, "", h, mw...)
}

// Route is a registered route handle used to name it.
type Route struct {
	r       *Router
	method  string
	pattern string
	ownName string
}

// Name registers route name for URL generation.
func (rt *Route) Name(name string) *Route {
	rt.r.mu.Lock()
	defer rt.r.mu.Unlock()
	if rt.ownName != "" && rt.r.byKey[rt.method+" "+rt.pattern] == rt.ownName {
		delete(rt.r.byKey, rt.method+" "+rt.pattern)
	}
	rt.ownName = name
	rt.r.names[name] = routeEntry{method: rt.method, pattern: rt.pattern}
	rt.r.byKey[rt.method+" "+rt.pattern] = name
	return rt
}

// URL builds the path for a named route, substituting {param} placeholders in
// order with params. Missing params are left in braces so mistakes are visible.
func (r *Router) URL(name string, params ...any) string {
	r.mu.RLock()
	entry, ok := r.names[name]
	r.mu.RUnlock()
	if !ok {
		return "/" + name
	}
	return substitute(entry.pattern, params...)
}

// HasRoute reports whether a named route exists.
func (r *Router) HasRoute(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.names[name]
	return ok
}

// substitute replaces each {param} placeholder in pattern, in order.
func substitute(pattern string, params ...any) string {
	if !strings.Contains(pattern, "{") || len(params) == 0 {
		return pattern
	}
	var b strings.Builder
	i := 0
	rest := pattern
	for {
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			b.WriteString(rest)
			break
		}
		end := strings.IndexByte(rest[start:], '}')
		if end < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:start])
		if i < len(params) {
			_, _ = fmt.Fprint(&b, params[i])
			i++
		} else {
			b.WriteString(rest[start : start+end+1])
		}
		rest = rest[start+end+1:]
	}
	return b.String()
}

// Routes lists all registered routes (powers `goisan route:list`).
func (r *Router) Routes() []RouteInfo {
	var out []RouteInfo
	_ = chi.Walk(r.mux, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		r.mu.RLock()
		name := r.byKey[method+" "+route]
		r.mu.RUnlock()
		out = append(out, RouteInfo{Method: method, Pattern: route, Name: name})
		return nil
	})
	return out
}

// Route model binding --------------------------------------------------------

// Resolver loads the model for a URL parameter. It returns an apperr (usually
// apperr.NotFound) when the model does not exist.
type Resolver func(ctx context.Context, id string) (any, error)

type boundKey struct{ name string }

// Bind returns middleware that resolves the named URL parameter through
// resolver and stores the result in the request context. Routes that do not
// carry the parameter pass through untouched, so the middleware can be
// installed on a whole group.
func Bind(param string, resolve Resolver) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			id := chi.URLParam(req, param)
			if id == "" {
				next.ServeHTTP(w, req)
				return
			}
			v, err := resolve(req.Context(), id)
			if err != nil {
				httpx.Error(w, req, err)
				return
			}
			next.ServeHTTP(w, req.WithContext(WithBound(req.Context(), param, v)))
		})
	}
}

// WithBound stores a bound model value under param.
func WithBound(ctx context.Context, param string, v any) context.Context {
	return context.WithValue(ctx, boundKey{param}, v)
}

// Bound retrieves the model bound for param. The zero value and false are
// returned when the route did not carry the parameter.
func Bound[T any](ctx context.Context, param string) (T, bool) {
	var zero T
	v, ok := ctx.Value(boundKey{param}).(T)
	if !ok {
		return zero, false
	}
	return v, true
}

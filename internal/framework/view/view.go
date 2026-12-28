// Package view renders templ components as HTTP responses and produces the
// framework's content-negotiated error responses (JSON envelope for API
// clients, a minimal HTML page for browsers).
package view

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/httpx"
	"github.com/altamkeen/myco/internal/framework/middleware"
)

// Renderer turns templ components into buffered HTTP responses. Buffering
// first means a template failure can still be reported as a clean 500.
type Renderer struct{}

// New returns a Renderer.
func New() *Renderer { return &Renderer{} }

// Render executes c into a buffer and writes it with the given status code.
func (v *Renderer) Render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error {
	if c == nil {
		return apperr.Internal(fmt.Errorf("view: nil component"))
	}
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		return apperr.Internal(fmt.Errorf("view: render: %w", err))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
	return nil
}

// Error is installed as httpx's error writer for web routes. API requests keep
// the JSON envelope; browser requests receive an HTML error page.
func (v *Renderer) Error(w http.ResponseWriter, r *http.Request, err error) {
	if WantsJSON(r) {
		httpx.Error(w, r, err)
		return
	}
	e, ok := apperr.As(err)
	if !ok {
		e = apperr.Internal(err)
	}
	status := apperr.Status(e)
	message := e.Message
	if e.Kind == apperr.KindInternal || message == "" {
		message = "An unexpected error occurred."
	}
	title := http.StatusText(status)
	if title == "" {
		title = "Error"
	}
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">")
	b.WriteString("<title>")
	fmt.Fprintf(&b, "%d %s", status, html.EscapeString(title))
	b.WriteString("</title><style>body{font-family:system-ui,sans-serif;margin:0;display:grid;place-items:center;min-height:100vh;background:#0f172a;color:#e2e8f0}")
	b.WriteString("main{max-width:32rem;padding:2rem;border:1px solid #334155;border-radius:12px;background:#1e293b}")
	b.WriteString("h1{margin:0 0 .5rem;font-size:2rem}p{color:#94a3b8}a{color:#38bdf8}</style></head><body><main>")
	fmt.Fprintf(&b, "<h1>%d %s</h1><p>%s</p><p><a href=\"/\">Back to dashboard</a></p>", status, html.EscapeString(title), html.EscapeString(message))
	b.WriteString("</main></body></html>")

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(b.String()))
}

// WantsJSON reports whether the request should receive a JSON response: any
// /api path, or an Accept header that prefers JSON over HTML.
func WantsJSON(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return true
	}
	accept := r.Header.Get("Accept")
	if !strings.Contains(accept, "application/json") {
		return false
	}
	return !strings.Contains(accept, "text/html") || strings.Index(accept, "application/json") < strings.Index(accept, "text/html")
}

// CSRFInput returns the hidden anti-forgery input used by templ forms:
//
//	@view.CSRFInput(r.Context())
func CSRFInput(ctx context.Context) templ.Component {
	return templ.Raw(`<input type="hidden" name="` +
		middleware.CSRFFormField + `" value="` + middleware.CSRFToken(ctx) + `">`)
}

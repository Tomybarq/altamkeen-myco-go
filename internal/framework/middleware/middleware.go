// Package middleware contains the global HTTP middleware stack shared by the
// web and API route groups: request IDs, structured access logs, panic
// recovery, CORS, Redis token-bucket rate limiting and CSRF protection.
//
// Every middleware has the plain net/http shape so it can be passed directly
// to router.Router.Use and router.Group.Use.
package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/altamkeen/myco/internal/framework/apperr"
	"github.com/altamkeen/myco/internal/framework/httpx"
)

// Middleware is the standard net/http middleware shape.
type Middleware = func(http.Handler) http.Handler

// RequestIDHeader is both read (when a trusted proxy/client sends one) and
// echoed on every response.
const RequestIDHeader = "X-Request-ID"

// RequestID assigns a request ID to every request, stores it in the context
// (httpx.RequestID) and echoes it in the X-Request-ID response header.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := sanitizeRequestID(r.Header.Get(RequestIDHeader))
			if id == "" {
				id = newRequestID()
			}
			w.Header().Set(RequestIDHeader, id)
			next.ServeHTTP(w, r.WithContext(httpx.WithRequestID(r.Context(), id)))
		})
	}
}

func sanitizeRequestID(in string) string {
	if in == "" || len(in) > 64 {
		return ""
	}
	for _, c := range in {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return ""
	}
	return in
}

func newRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("req-%d", time.Now().UnixNano())
	}
	return "req-" + hex.EncodeToString(b[:])
}

// statusRecorder captures the status code and response size for logging and
// metrics without altering the response.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer (Flusher,
// Hijacker) so streaming handlers are unaffected.
func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Logger emits one structured access log line per request via slog.
func Logger(log *slog.Logger) Middleware {
	if log == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			level := slog.LevelInfo
			switch {
			case status >= 500:
				level = slog.LevelError
			case status >= 400:
				level = slog.LevelWarn
			}
			log.Log(r.Context(), level, "http request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Int("bytes", rec.bytes),
				slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000.0),
				slog.String("request_id", httpx.RequestID(r.Context())),
				slog.String("remote", clientIP(r)),
			)
		})
	}
}

// Recoverer turns a panic into a logged error and a generic 500 envelope
// instead of tearing down the process.
func Recoverer(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			defer func(ctx context.Context) {
				if rec := recover(); rec != nil {
					if log != nil {
						log.ErrorContext(ctx, "panic recovered",
							slog.Any("panic", rec),
							slog.String("method", r.Method),
							slog.String("path", r.URL.Path),
							slog.String("request_id", httpx.RequestID(ctx)),
							slog.String("stack", string(debug.Stack())),
						)
					}
					httpx.Error(w, r, apperr.Internal(fmt.Errorf("panic: %v", rec)))
				}
			}(ctx)
			next.ServeHTTP(w, r)
		})
	}
}

// clientIP extracts the best-effort client address. Forwarded headers are
// only trusted when the reverse proxy in front of the app sets them.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if ip, _, ok := strings.Cut(xff, ","); ok {
			return strings.TrimSpace(ip)
		}
		return strings.TrimSpace(xff)
	}
	if rip := r.Header.Get("X-Real-IP"); rip != "" {
		return rip
	}
	host := r.RemoteAddr
	if i := strings.LastIndexByte(host, ':'); i > 0 {
		host = host[:i]
	}
	return host
}

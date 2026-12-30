// Command server is the local preview HTTP server. It proves the full request
// chain (chi router -> templ views -> pgx pool -> Postgres) without exposing
// the full application surface yet.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/altamkeen/myco/internal/framework/auth"
	"github.com/altamkeen/myco/internal/framework/config"
	"github.com/altamkeen/myco/internal/framework/middleware"
	"github.com/altamkeen/myco/internal/framework/router"
	"github.com/altamkeen/myco/internal/framework/telemetry"
	"github.com/altamkeen/myco/internal/framework/view"
	"github.com/altamkeen/myco/resources/views"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "server:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := telemetry.NewLogger(cfg.Telemetry, cfg.App.Debug)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Tracing is optional: with no OTEL_EXPORTER_OTLP_ENDPOINT configured the
	// pipeline installs a no-op provider and continues.
	if shutdownTracing, err := telemetry.SetupTracing(ctx, cfg.Telemetry); err != nil {
		log.Warn("tracing disabled: exporter setup failed", slog.String("error", err.Error()))
	} else {
		defer func() {
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := shutdownTracing(flushCtx); err != nil {
				log.Warn("tracing shutdown failed", slog.String("error", err.Error()))
			}
		}()
	}

	pool, err := openPool(ctx, resolveDSN(cfg), log)
	if err != nil {
		return err
	}
	defer pool.Close()

	app, closeApp := openApp(ctx, cfg, log)
	defer closeApp()

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = fmt.Sprintf(":%d", cfg.App.Port)
	}

	metrics := telemetry.NewMetrics()
	srv := &http.Server{
		Addr:              addr,
		Handler:           newHandler(cfg, pool, log, metrics, app),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("HTTP server listening",
			slog.String("addr", addr),
			slog.String("env", cfg.App.Env),
			slog.Bool("cookie_secure", cfg.App.CookieSecure))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("http: listen: %w", err)
		}
		return nil
	case <-ctx.Done():
	}

	stop()
	log.Info("shutdown signal received; draining connections for up to 10s")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http: graceful shutdown: %w", err)
	}
	log.Info("server stopped")
	return nil
}

// resolveDSN prefers DATABASE_URL (environment or .env). When DATABASE_URL is
// absent, config.Load keeps its own placeholder (the "myco" user on
// localhost:5432); the server then uses OLTP_DSN (the same database the bond
// pages use, so /readyz checks what the app really serves), and only without
// it falls back to the local myco database on port 54322:
// host.docker.internal inside a container, localhost on the Windows host.
func resolveDSN(cfg *config.Config) string {
	if cfg.DB.DSN != "" && !isConfigPlaceholderDSN(cfg.DB.DSN) {
		return cfg.DB.DSN
	}
	if dsn := os.Getenv("OLTP_DSN"); dsn != "" {
		return dsn
	}
	host := "localhost"
	if _, err := os.Stat("/.dockerenv"); err == nil {
		host = "host.docker.internal"
	}
	return "postgres://app_rw@" + host + ":54322/myco?sslmode=disable"
}

// isConfigPlaceholderDSN reports whether dsn is config.Load's built-in
// fallback rather than a user-supplied DATABASE_URL.
func isConfigPlaceholderDSN(dsn string) bool {
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil {
		return false
	}
	return u.User.Username() == "myco" && u.Hostname() == "localhost" && u.Port() == "5432"
}

func openPool(ctx context.Context, dsn string, log *slog.Logger) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("db: parse DATABASE_URL: %w", err)
	}
	poolCfg.MaxConns = 5
	poolCfg.MinConns = 1
	poolCfg.HealthCheckPeriod = 30 * time.Second

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("db: create pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		log.Warn("database not reachable at startup; /readyz reports 503 until it recovers",
			slog.String("error", err.Error()))
	} else {
		log.Info("database connected",
			slog.String("host", poolCfg.ConnConfig.Host),
			slog.Int("port", int(poolCfg.ConnConfig.Port)),
			slog.String("database", poolCfg.ConnConfig.Database),
			slog.String("user", poolCfg.ConnConfig.User))
	}
	return pool, nil
}

type healthResponse struct {
	Status string `json:"status"`
	DB     string `json:"db"`
}

func newHandler(cfg *config.Config, pool *pgxpool.Pool, log *slog.Logger, metrics *telemetry.Metrics, app appHandlers) http.Handler {
	renderer := view.New()

	r := router.New()
	r.Use(
		middleware.RequestID(),
		middleware.Logger(log),
		middleware.Recoverer(log),
		metrics.HTTPMiddleware,
	)

	// Browser pages receive the CSRF double-submit cookie; health and metrics
	// endpoints stay cookie-free for probes and scrapers.
	r.Group("", func(g *router.Group) {
		g.Use(middleware.CSRF(cfg.App.CookieSecure))
		if app.auth != nil {
			// Attaches the signed-in user when present (sign-out button) and
			// never rejects; protected routes add RequireWebAuth below.
			g.Use(app.auth.Identify())
		}
		g.Get("/", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if err := renderer.Render(w, req, http.StatusOK, views.Home()); err != nil {
				renderer.Error(w, req, err)
			}
		}))
		g.Get("/currencies", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			items, err := loadCurrencies(req.Context(), pool)
			if err != nil {
				log.ErrorContext(req.Context(), "load currencies failed", slog.String("error", err.Error()))
				renderer.Error(w, req, err)
				return
			}
			if err := renderer.Render(w, req, http.StatusOK, views.Currencies(items)); err != nil {
				renderer.Error(w, req, err)
			}
		}))
		// Application pages exist only with authentication wired (ADR-0006):
		// the session decides the tenant, the URL id must match it.
		if app.auth == nil {
			return
		}
		s := app.session
		g.Get("/login", http.HandlerFunc(s.Form)).Name("login")
		g.Post("/login", http.HandlerFunc(s.Login), middleware.RateLimit(app.rdb, middleware.RateLimitConfig{
			Name: "login", Rate: 5.0 / 60, Burst: 5, KeyFunc: middleware.LoginKey(""), Prefix: cfg.Redis.Prefix,
		})).Name("login.store")
		g.Post("/logout", http.HandlerFunc(s.Logout)).Name("logout")

		signedIn := app.auth.RequireWebAuth("/login")
		member := auth.RequireAssociation(func(req *http.Request) string { return chi.URLParam(req, "association") })
		assoc := func(h http.HandlerFunc) http.Handler { return signedIn(member(h)) }
		platform := func(h http.HandlerFunc) http.Handler { return signedIn(auth.RequirePlatform()(h)) }
		if d := app.dash; d != nil {
			g.Get("/associations/{association}/dashboard", assoc(d.Association)).Name("dashboard.association")
			g.Get("/platform/dashboard", platform(d.Platform)).Name("dashboard.platform")
		}
		if b := app.bonds; b != nil {
			g.Get("/associations/{association}/bonds", assoc(b.List)).Name("bonds.index")
			g.Get("/associations/{association}/bonds/new", assoc(b.New)).Name("bonds.create")
			g.Post("/associations/{association}/bonds", assoc(b.Issue)).Name("bonds.store")
			g.Get("/associations/{association}/bonds/{bond}", assoc(b.Show)).Name("bonds.show")
			g.Post("/associations/{association}/bonds/{bond}/pay", assoc(b.Pay)).Name("bonds.pay")
		}
	})

	r.Group("", func(g *router.Group) {
		g.Get("/healthz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			db := "down"
			if dbUp(req.Context(), pool) {
				db = "up"
			}
			writeJSON(w, http.StatusOK, healthResponse{Status: "ok", DB: db})
		}))
		g.Get("/readyz", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if dbUp(req.Context(), pool) {
				writeJSON(w, http.StatusOK, healthResponse{Status: "ready", DB: "up"})
				return
			}
			writeJSON(w, http.StatusServiceUnavailable, healthResponse{Status: "not ready", DB: "down"})
		}))
		g.Get("/metrics", metrics.Handler())
	})

	return r
}

func dbUp(ctx context.Context, pool *pgxpool.Pool) bool {
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return pool.Ping(pingCtx) == nil
}

func loadCurrencies(ctx context.Context, pool *pgxpool.Pool) ([]views.CurrencyRow, error) {
	rows, err := pool.Query(ctx, `SELECT code, name_ar, name_en FROM currencies ORDER BY code`)
	if err != nil {
		return nil, fmt.Errorf("query currencies: %w", err)
	}
	defer rows.Close()

	var items []views.CurrencyRow
	for rows.Next() {
		var item views.CurrencyRow
		if err := rows.Scan(&item.Code, &item.NameAr, &item.NameEn); err != nil {
			return nil, fmt.Errorf("scan currency: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate currencies: %w", err)
	}
	return items, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

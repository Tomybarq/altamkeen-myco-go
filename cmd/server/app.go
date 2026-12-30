package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/altamkeen/myco/app/http/bonds"
	"github.com/altamkeen/myco/app/http/dashboard"
	"github.com/altamkeen/myco/app/http/session"
	"github.com/altamkeen/myco/app/repositories/postgres"
	"github.com/altamkeen/myco/internal/analytics/cache"
	chstore "github.com/altamkeen/myco/internal/analytics/clickhouse"
	"github.com/altamkeen/myco/internal/framework/auth"
	"github.com/altamkeen/myco/internal/framework/config"
	"github.com/altamkeen/myco/internal/framework/view"
	"github.com/altamkeen/myco/internal/orm"
)

// appHandlers are the application routes. With auth nil nothing but the
// public pages is mounted; a nil dash or bonds field is not mounted.
type appHandlers struct {
	auth    *auth.Authenticator
	session *session.Handlers
	rdb     *redis.Client
	dash    *dashboard.Handlers
	bonds   *bonds.Handlers
}

// openApp wires the application from the environment:
//
//	OLTP_DSN                                   app_rw Postgres DSN: login, bond pages, names (required)
//	REDIS_ADDR, REDIS_PASSWORD, REDIS_PREFIX   sessions, login rate limit, dashboard cache (required)
//	PLATFORM_DSN                               app_platform DSN: audit rows for operator logins (optional)
//	CH_ADDR, CH_USER, CH_PASSWORD, CH_DATABASE  ClickHouse: dashboards (optional)
//
// Every page under /associations and /platform requires a signed-in user
// (ADR-0006). Without Postgres or Redis nobody could sign in, so no
// application page is mounted in any environment.
func openApp(ctx context.Context, cfg *config.Config, log *slog.Logger) (appHandlers, func()) {
	var (
		app     appHandlers
		closers []func()
	)
	closeAll := func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	dsn := os.Getenv("OLTP_DSN")
	if dsn == "" {
		dsn = os.Getenv("LABELS_DSN")
	}
	if dsn == "" {
		log.Warn("application pages disabled: OLTP_DSN not set (sign-in needs Postgres)")
		return app, closeAll
	}
	oltp, err := orm.Open(ctx, dsn, 8, 4, 30*time.Minute)
	if err != nil {
		log.Warn("application pages disabled: Postgres unreachable", slog.String("error", err.Error()))
		return app, closeAll
	}
	closers = append(closers, func() { _ = oltp.Close() })

	rdb, err := openRedis(ctx, cfg)
	if err != nil {
		log.Warn("application pages disabled: Redis unreachable (sessions need it)", slog.String("error", err.Error()))
		return app, closeAll
	}
	closers = append(closers, func() { _ = rdb.Close() })
	app.rdb = rdb

	var platformDB *orm.DB
	if pdsn := os.Getenv("PLATFORM_DSN"); pdsn != "" {
		if db, err := orm.Open(ctx, pdsn, 2, 1, 30*time.Minute); err != nil {
			log.Warn("platform audit pool disabled", slog.String("error", err.Error()))
		} else {
			platformDB = db
			closers = append(closers, func() { _ = db.Close() })
		}
	}

	renderer := view.New()
	app.auth = auth.New(oltp, rdb, auth.WithPrefix(cfg.Redis.Prefix), auth.WithCookieSecure(cfg.App.CookieSecure))
	app.session = &session.Handlers{
		Auth: app.auth, Store: postgres.NewAuthRepo(oltp, platformDB), View: renderer, Log: log,
	}
	app.bonds = &bonds.Handlers{
		Bonds: postgres.NewBondRepo(oltp), Labels: postgres.NewLabels(oltp), View: renderer, Log: log,
		Param: chi.URLParam,
	}
	if dash, closeDash := openDashboards(ctx, log, rdb, oltp); dash != nil {
		app.dash = dash
		closers = append(closers, closeDash)
	} else {
		// Without dashboards users land on what exists.
		app.session.Home = func(p auth.Principal) string {
			if p.IsPlatform() {
				return "/"
			}
			return fmt.Sprintf("/associations/%d/bonds", p.AssociationID)
		}
	}
	log.Info("application wired",
		slog.Bool("dashboards", app.dash != nil), slog.Bool("platform_audit", platformDB != nil),
		slog.Bool("cookie_secure", cfg.App.CookieSecure))
	return app, closeAll
}

// openRedis connects to config.Redis (REDIS_ADDR, REDIS_PASSWORD, REDIS_DB).
func openRedis(ctx context.Context, cfg *config.Config) (*redis.Client, error) {
	rdb := redis.NewClient(&redis.Options{Addr: cfg.Redis.Addr, Password: cfg.Redis.Password, DB: cfg.Redis.DB})
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := rdb.Ping(pctx).Err(); err != nil {
		_ = rdb.Close()
		return nil, err
	}
	return rdb, nil
}

// openDashboards wires the ClickHouse dashboards behind the Redis cache; it
// returns nil when CH_ADDR is unset or ClickHouse is unreachable.
func openDashboards(ctx context.Context, log *slog.Logger, rdb *redis.Client, oltp *orm.DB) (*dashboard.Handlers, func()) {
	addr := os.Getenv("CH_ADDR")
	if addr == "" {
		log.Info("dashboards disabled: CH_ADDR not set")
		return nil, nil
	}
	db := os.Getenv("CH_DATABASE")
	if db == "" {
		db = "altamkeen"
	}
	conn, err := chstore.Open(ctx, addr, db, os.Getenv("CH_USER"), os.Getenv("CH_PASSWORD"), 5*time.Second)
	if err != nil {
		log.Warn("dashboards disabled: ClickHouse unreachable", slog.String("error", err.Error()))
		return nil, nil
	}
	repo := chstore.New(conn)
	return &dashboard.Handlers{
		Analytics: cache.New(repo, cache.RedisStore{C: rdb}), Cached: true,
		Labels: postgres.NewLabels(oltp), View: view.New(), Log: log, Source: "ClickHouse",
		AssociationParam: func(r *http.Request) string { return chi.URLParam(r, "association") },
	}, func() { _ = repo.Close() }
}

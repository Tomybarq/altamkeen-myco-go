package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/altamkeen/myco/app/http/bonds"
	"github.com/altamkeen/myco/app/http/dashboard"
	"github.com/altamkeen/myco/app/repositories/postgres"
	"github.com/altamkeen/myco/internal/analytics/cache"
	chstore "github.com/altamkeen/myco/internal/analytics/clickhouse"
	"github.com/altamkeen/myco/internal/framework/config"
	"github.com/altamkeen/myco/internal/framework/view"
	"github.com/altamkeen/myco/internal/orm"
)

// appHandlers are the preview application routes; a nil field is not mounted.
type appHandlers struct {
	dash  *dashboard.Handlers
	bonds *bonds.Handlers
}

// openApp wires the preview application from the environment:
//
//	CH_ADDR, CH_USER, CH_PASSWORD, CH_DATABASE  ClickHouse: dashboards
//	REDIS_ADDR, REDIS_PASSWORD                 read-through cache for dashboards (optional)
//	OLTP_DSN                                   app_rw Postgres DSN: bond pages and names
//
// None of these routes carry authentication yet, so nothing is mounted when
// APP_ENV is production.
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
	if cfg.App.Env == "production" {
		log.Warn("preview dashboards and bond pages have no authentication; not mounted in production")
		return app, closeAll
	}
	renderer := view.New()

	var oltp *orm.DB
	dsn := os.Getenv("OLTP_DSN")
	if dsn == "" {
		dsn = os.Getenv("LABELS_DSN")
	}
	if dsn != "" {
		db, err := orm.Open(ctx, dsn, 8, 4, 30*time.Minute)
		if err != nil {
			log.Warn("bond pages disabled: Postgres unreachable", slog.String("error", err.Error()))
		} else {
			oltp = db
			closers = append(closers, func() { _ = db.Close() })
			app.bonds = &bonds.Handlers{
				Bonds: postgres.NewBondRepo(db), Labels: postgres.NewLabels(db), View: renderer, Log: log,
				Param: chi.URLParam,
			}
		}
	} else {
		log.Info("bond pages disabled: OLTP_DSN not set")
	}

	if addr := os.Getenv("CH_ADDR"); addr != "" {
		db := os.Getenv("CH_DATABASE")
		if db == "" {
			db = "altamkeen"
		}
		conn, err := chstore.Open(ctx, addr, db, os.Getenv("CH_USER"), os.Getenv("CH_PASSWORD"), 5*time.Second)
		if err != nil {
			log.Warn("dashboards disabled: ClickHouse unreachable", slog.String("error", err.Error()))
		} else {
			repo := chstore.New(conn)
			closers = append(closers, func() { _ = repo.Close() })
			h := &dashboard.Handlers{
				Analytics: repo, View: renderer, Log: log, Source: "ClickHouse",
				AssociationParam: func(r *http.Request) string { return chi.URLParam(r, "association") },
			}
			if raddr := os.Getenv("REDIS_ADDR"); raddr != "" {
				rdb := redis.NewClient(&redis.Options{Addr: raddr, Password: os.Getenv("REDIS_PASSWORD")})
				pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				perr := rdb.Ping(pctx).Err()
				cancel()
				if perr != nil {
					log.Warn("dashboard cache disabled: Redis unreachable", slog.String("error", perr.Error()))
					_ = rdb.Close()
				} else {
					h.Analytics = cache.New(repo, cache.RedisStore{C: rdb})
					h.Cached = true
					closers = append(closers, func() { _ = rdb.Close() })
				}
			}
			if oltp != nil {
				h.Labels = postgres.NewLabels(oltp)
			}
			app.dash = h
		}
	} else {
		log.Info("dashboards disabled: CH_ADDR not set")
	}

	log.Info("preview app wired",
		slog.Bool("dashboards", app.dash != nil), slog.Bool("bonds", app.bonds != nil),
		slog.Bool("redis_cache", app.dash != nil && app.dash.Cached))
	return app, closeAll
}

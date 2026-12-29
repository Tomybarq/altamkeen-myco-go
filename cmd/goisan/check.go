package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/redis/go-redis/v9"

	chstore "github.com/altamkeen/myco/internal/analytics/clickhouse"
	"github.com/altamkeen/myco/internal/framework/console"
	"github.com/altamkeen/myco/internal/orm"
)

// runDBCheck pings each configured store with read-only queries. A store with
// no address configured is reported as skipped, not as a failure.
func runDBCheck(ctx context.Context, args []string, out io.Writer) error {
	var dsn, chAddr, chUser, chPass, redisAddr string
	if _, err := console.FlagSet("db:check", out, args, func(fs *flag.FlagSet) {
		fs.StringVar(&dsn, "dsn", envOr("OLTP_DSN", os.Getenv("MIGRATE_DSN")), "Postgres DSN (env OLTP_DSN or MIGRATE_DSN)")
		fs.StringVar(&chAddr, "ch-addr", os.Getenv("CH_ADDR"), "ClickHouse native address (env CH_ADDR)")
		fs.StringVar(&chUser, "ch-user", envOr("CH_USER", "default"), "ClickHouse user")
		fs.StringVar(&chPass, "ch-password", os.Getenv("CH_PASSWORD"), "ClickHouse password")
		fs.StringVar(&redisAddr, "redis-addr", os.Getenv("REDIS_ADDR"), "Redis address (env REDIS_ADDR)")
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	failed := 0
	line := func(store, msg string, err error) {
		if err != nil {
			failed++
			_, _ = fmt.Fprintf(out, "  %-10s FAIL  %v\n", store, err)
			return
		}
		_, _ = fmt.Fprintf(out, "  %-10s %s\n", store, msg)
	}

	if dsn == "" {
		line("postgres", "skipped (no DSN)", nil)
	} else if db, err := orm.Open(ctx, dsn, 1, 1, time.Minute); err != nil {
		line("postgres", "", err)
	} else {
		var user, ver string
		err := db.QueryRowContext(ctx, "SELECT current_user, current_setting('server_version')").Scan(&user, &ver)
		_ = db.Close()
		line("postgres", fmt.Sprintf("ok  PostgreSQL %s as %s", ver, user), err)
	}

	if chAddr == "" {
		line("clickhouse", "skipped (no CH_ADDR)", nil)
	} else if conn, err := chstore.Open(ctx, chAddr, "default", chUser, chPass, 5*time.Second); err != nil {
		line("clickhouse", "", err)
	} else {
		var ver string
		err := conn.QueryRow(ctx, "SELECT version()").Scan(&ver)
		_ = conn.Close()
		line("clickhouse", "ok  ClickHouse "+ver, err)
	}

	if redisAddr == "" {
		line("redis", "skipped (no REDIS_ADDR)", nil)
	} else {
		rdb := redis.NewClient(&redis.Options{Addr: redisAddr, Password: os.Getenv("REDIS_PASSWORD")})
		err := rdb.Ping(ctx).Err()
		_ = rdb.Close()
		line("redis", "ok  "+redisAddr, err)
	}
	if failed > 0 {
		return fmt.Errorf("%d store(s) unreachable", failed)
	}
	return nil
}

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/altamkeen/myco/database"
	chstore "github.com/altamkeen/myco/internal/analytics/clickhouse"
	"github.com/altamkeen/myco/internal/framework/console"
	"github.com/altamkeen/myco/internal/framework/migrator"
	"github.com/altamkeen/myco/internal/orm"
)

// target holds the connection flags shared by the migrate commands.
type target struct {
	store                  string
	dsn                    string
	chAddr, chUser, chPass string
	chDB                   string
	force                  bool
	step                   int
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func parseTarget(name string, args []string, out io.Writer, withStep bool) (target, error) {
	var t target
	_, err := console.FlagSet(name, out, args, func(fs *flag.FlagSet) {
		fs.StringVar(&t.store, "store", "all", "pg, ch or all")
		fs.StringVar(&t.dsn, "dsn", os.Getenv("MIGRATE_DSN"), "Postgres DSN of the migrator role (env MIGRATE_DSN)")
		fs.StringVar(&t.chAddr, "ch-addr", os.Getenv("CH_ADDR"), "ClickHouse native address host:port (env CH_ADDR)")
		fs.StringVar(&t.chUser, "ch-user", envOr("CH_USER", "default"), "ClickHouse user (env CH_USER)")
		fs.StringVar(&t.chPass, "ch-password", os.Getenv("CH_PASSWORD"), "ClickHouse password (env CH_PASSWORD)")
		fs.StringVar(&t.chDB, "ch-database", envOr("CH_DATABASE", "altamkeen"), "ClickHouse database (env CH_DATABASE)")
		fs.BoolVar(&t.force, "force", false, "allow running when APP_ENV=production")
		if withStep {
			fs.IntVar(&t.step, "step", 1, "Postgres batches / ClickHouse migrations to revert")
		}
	})
	if err != nil {
		return t, err
	}
	switch t.store {
	case "pg", "ch", "all":
	default:
		return t, console.Usagef("--store must be pg, ch or all, got %q", t.store)
	}
	return t, nil
}

func (t target) wantPG() bool { return t.store == "pg" || t.store == "all" }
func (t target) wantCH() bool { return t.store == "ch" || t.store == "all" }

// hostedHosts are managed databases the project must never migrate from here.
var hostedHosts = []string{"supabase.co", "supabase.com"}

// guard refuses hosted targets always and production unless --force.
func guard(t target, write bool) error {
	if t.wantPG() {
		if t.dsn == "" {
			return console.Usagef("no Postgres target: pass --dsn or set MIGRATE_DSN (DATABASE_URL is ignored on purpose)")
		}
		u, err := url.Parse(t.dsn)
		if err != nil || u.Host == "" {
			return console.Usagef("--dsn is not a postgres:// URL")
		}
		for _, h := range hostedHosts {
			if strings.HasSuffix(strings.ToLower(u.Hostname()), h) {
				return fmt.Errorf("refusing %s: hosted Supabase is never migrated by goisan", u.Hostname())
			}
		}
	}
	if t.wantCH() && t.chAddr == "" {
		return console.Usagef("no ClickHouse target: pass --ch-addr or set CH_ADDR (or use --store pg)")
	}
	if write && os.Getenv("APP_ENV") == "production" && !t.force {
		return errors.New("APP_ENV=production: re-run with --force after the change is approved")
	}
	return nil
}

func openPG(ctx context.Context, t target) (*migrator.Postgres, func(), error) {
	db, err := orm.Open(ctx, t.dsn, 2, 1, 5*time.Minute)
	if err != nil {
		return nil, nil, fmt.Errorf("postgres: %w", err)
	}
	return migrator.NewPostgres(db.SQLDB(), database.FS, database.PostgresDir), func() { _ = db.Close() }, nil
}

// openCH connects to the server's default database (the target database may
// not exist yet) and creates the target so the tracking table has a home.
func openCH(ctx context.Context, t target) (*migrator.ClickHouse, func(), error) {
	conn, err := chstore.Open(ctx, t.chAddr, "default", t.chUser, t.chPass, 10*time.Second)
	if err != nil {
		return nil, nil, fmt.Errorf("clickhouse: %w", err)
	}
	if err := ensureCHDatabase(ctx, conn, t.chDB); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	return migrator.NewClickHouse(conn, database.FS, database.ClickHouseDir, t.chDB), func() { _ = conn.Close() }, nil
}

func ensureCHDatabase(ctx context.Context, conn driver.Conn, name string) error {
	for _, r := range name {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return console.Usagef("invalid ClickHouse database name %q", name)
		}
	}
	if err := conn.Exec(ctx, "CREATE DATABASE IF NOT EXISTS "+name); err != nil {
		return fmt.Errorf("clickhouse: create database %s: %w", name, err)
	}
	return nil
}

func runMigrate(ctx context.Context, args []string, out io.Writer) error {
	t, err := parseTarget("migrate", args, out, false)
	if err != nil {
		return err
	}
	if err := guard(t, true); err != nil {
		return err
	}
	// Ordering rule: Postgres first, then ClickHouse.
	if t.wantPG() {
		m, closeFn, err := openPG(ctx, t)
		if err != nil {
			return err
		}
		applied, err := m.Up(ctx)
		closeFn()
		report(out, "postgres", "applied", applied)
		if err != nil {
			return err
		}
	}
	if t.wantCH() {
		m, closeFn, err := openCH(ctx, t)
		if err != nil {
			return err
		}
		applied, err := m.Up(ctx)
		closeFn()
		report(out, "clickhouse", "applied", applied)
		if err != nil {
			return err
		}
	}
	return nil
}

func runRollback(ctx context.Context, args []string, out io.Writer) error {
	t, err := parseTarget("migrate:rollback", args, out, true)
	if err != nil {
		return err
	}
	if t.store == "all" {
		return console.Usagef("rollback needs one store: --store pg or --store ch")
	}
	if err := guard(t, true); err != nil {
		return err
	}
	if t.wantPG() {
		m, closeFn, err := openPG(ctx, t)
		if err != nil {
			return err
		}
		defer closeFn()
		reverted, err := m.Rollback(ctx, t.step)
		report(out, "postgres", "reverted", reverted)
		return err
	}
	m, closeFn, err := openCH(ctx, t)
	if err != nil {
		return err
	}
	defer closeFn()
	reverted, err := m.Down(ctx, t.step)
	report(out, "clickhouse", "reverted", reverted)
	return err
}

func runStatus(ctx context.Context, args []string, out io.Writer) error {
	t, err := parseTarget("migrate:status", args, out, false)
	if err != nil {
		return err
	}
	if err := guard(t, false); err != nil {
		return err
	}
	if t.wantPG() {
		m, closeFn, err := openPG(ctx, t)
		if err != nil {
			return err
		}
		st, err := m.Status(ctx)
		closeFn()
		if err != nil {
			return err
		}
		printStatus(out, "postgres", st)
	}
	if t.wantCH() {
		m, closeFn, err := openCH(ctx, t)
		if err != nil {
			return err
		}
		st, err := m.Status(ctx)
		closeFn()
		if err != nil {
			return err
		}
		printStatus(out, "clickhouse", st)
	}
	return nil
}

func report(out io.Writer, store, verb string, versions []string) {
	_, _ = fmt.Fprintf(out, "%s: %d %s\n", store, len(versions), verb)
	for _, v := range versions {
		_, _ = fmt.Fprintf(out, "  %s\n", v)
	}
}

func printStatus(out io.Writer, store string, st []migrator.MigrationStatus) {
	pending := 0
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "%s\nVERSION\tNAME\tSTATE\tBATCH\tAPPLIED AT\n", store)
	for _, s := range st {
		state, at, batch := "pending", "", ""
		if s.Applied {
			state = "applied"
			if !s.AppliedAt.IsZero() {
				at = s.AppliedAt.UTC().Format("2006-01-02 15:04")
			}
			if s.Batch > 0 {
				batch = fmt.Sprint(s.Batch)
			}
		} else {
			pending++
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Version, s.Name, state, batch, at)
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintf(out, "%d migrations, %d pending\n\n", len(st), pending)
}

// Command supabase-check is a minimal connectivity runner for the Supabase
// integration. It loads configuration, connects to Postgres through the app
// ORM pool, and prints a read-only summary of the connection and schema.
//
// With -migrate it first applies pending Postgres migrations through the app
// migrator, which is how the 15 OLTP migrations are verified on a clean local
// Postgres. No rows are written and no todos table is created.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/altamkeen/myco/database"
	"github.com/altamkeen/myco/internal/framework/config"
	"github.com/altamkeen/myco/internal/framework/migrator"
	"github.com/altamkeen/myco/internal/orm"
)

func main() {
	migrate := flag.Bool("migrate", false, "apply pending Postgres migrations before checking")
	flag.Parse()

	if err := run(context.Background(), *migrate); err != nil {
		fmt.Fprintln(os.Stderr, "supabase-check:", err)
		os.Exit(1)
	}
}

func run(parent context.Context, migrateUp bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	fmt.Printf("app env: %s\n", cfg.App.Env)
	fmt.Printf("supabase url set: %t\n", cfg.Supabase.URL != "")
	fmt.Printf("supabase publishable key set: %t\n", cfg.Supabase.PublishableKey != "")
	fmt.Printf("supabase jwks url set: %t\n", cfg.Supabase.JWKSURL != "")
	fmt.Printf("supabase secret key set: %t (value never printed)\n", cfg.Supabase.SecretKey != "")
	fmt.Printf("database target: %s\n", redactDSN(cfg.DB.DSN))

	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()

	db, err := orm.Open(ctx, cfg.DB.DSN, cfg.DB.MaxOpenConns, cfg.DB.MaxIdleConns, cfg.DB.ConnMaxLifetime)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	runner := migrator.NewPostgres(db.SQLDB(), database.FS, database.PostgresDir)
	if migrateUp {
		applied, err := runner.Up(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("migrations applied this run: %d\n", len(applied))
		for _, v := range applied {
			fmt.Println("  +", v)
		}
	}

	var (
		databaseName  string
		currentUser   string
		serverVersion string
	)
	if err := db.QueryRowContext(ctx,
		`SELECT current_database(), current_user, current_setting('server_version')`,
	).Scan(&databaseName, &currentUser, &serverVersion); err != nil {
		return err
	}
	fmt.Printf("connected: database=%s user=%s server=%s\n", databaseName, currentUser, serverVersion)

	status, err := runner.Status(ctx)
	if err != nil {
		// goisan_migrations is migrator-only, so runtime roles cannot read it.
		fmt.Printf("migrations: unavailable for this role: %v\n", err)
	} else {
		appliedCount := 0
		for _, s := range status {
			if s.Applied {
				appliedCount++
			}
		}
		fmt.Printf("migrations: %d/%d applied\n", appliedCount, len(status))
	}

	var tables int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`,
	).Scan(&tables); err != nil {
		return err
	}
	fmt.Printf("public tables: %d\n", tables)

	// Read-only sample from a reference table seeded by migration 0002, so the
	// check proves the app reads migrated data without writing anything.
	rows, err := db.QueryContext(ctx, `SELECT code, name_en FROM currencies ORDER BY code LIMIT 5`)
	if err != nil {
		fmt.Printf("sample read (currencies): unavailable: %v\n", err)
		return nil
	}
	defer func() { _ = rows.Close() }()
	fmt.Println("sample read (currencies):")
	for rows.Next() {
		var code, name string
		if err := rows.Scan(&code, &name); err != nil {
			return err
		}
		fmt.Printf("  %s %s\n", code, name)
	}
	return rows.Err()
}

// redactDSN strips credentials from a Postgres URL before printing it.
func redactDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "(unparseable DSN)"
	}
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	return u.String()
}

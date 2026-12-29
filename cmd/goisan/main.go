// Command goisan is the Artisan-style CLI: migrations for both stores,
// migration scaffolding and a connectivity check.
//
// It never reads DATABASE_URL: migrations target an explicit --dsn (or
// MIGRATE_DSN) so a .env pointed at a hosted database can't be migrated by
// accident. Hosted Supabase hosts are refused outright.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/altamkeen/myco/internal/framework/console"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := newKernel(os.Stdout, os.Stderr).Run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func newKernel(out, errOut io.Writer) *console.Kernel {
	k := console.New("goisan " + version)
	k.SetOutput(out, errOut)
	k.Register(
		console.Command{Name: "migrate", Description: "Apply pending migrations (--store pg|ch|all)", Run: runMigrate},
		console.Command{Name: "migrate:status", Description: "Show applied and pending migrations per store", Run: runStatus},
		console.Command{Name: "migrate:rollback", Description: "Revert the last Postgres batch(es) or ClickHouse step(s) (--step N)", Run: runRollback},
		console.Command{Name: "make:migration", Description: "Create the next numbered up/down pair: make:migration <name> --store pg|ch", Run: runMakeMigration},
		console.Command{Name: "db:check", Description: "Check connectivity to Postgres, ClickHouse and Redis (read-only)", Run: runDBCheck},
	)
	return k
}

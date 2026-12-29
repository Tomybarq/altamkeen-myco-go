package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/altamkeen/myco/internal/framework/console"
)

var (
	migName = regexp.MustCompile("^[a-z][a-z0-9_]{2,60}$")
	migFile = regexp.MustCompile(`^(\d{4})_[a-z0-9_]+\.up\.sql$`)
)

// frozen are the last migrations of design v1; new work starts after them.
var frozen = map[string]int{"pg": 16, "ch": 9}

func runMakeMigration(_ context.Context, args []string, out io.Writer) error {
	var store, root string
	rest, err := console.FlagSet("make:migration", out, args, func(fs *flag.FlagSet) {
		fs.StringVar(&store, "store", "", "pg or ch (required)")
		fs.StringVar(&root, "root", ".", "repository root")
	})
	if err != nil {
		return err
	}
	if len(rest) != 1 || !migName.MatchString(rest[0]) {
		return console.Usagef("usage: make:migration <snake_case_name> --store pg|ch")
	}
	dir := map[string]string{"pg": "postgres", "ch": "clickhouse"}[store]
	if dir == "" {
		return console.Usagef("--store must be pg or ch")
	}
	path, err := newMigration(filepath.Join(root, "database", "migrations", dir), store, rest[0])
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "created %s.up.sql and .down.sql\n", path)
	_, _ = fmt.Fprintln(out, "design v1 is frozen: add an ADR in docs/adr/ explaining this change before merging.")
	return nil
}

// newMigration writes the next numbered pair in dir and returns its base path.
func newMigration(dir, store, name string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", dir, err)
	}
	next := frozen[store]
	for _, e := range entries {
		if m := migFile.FindStringSubmatch(e.Name()); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > next {
				next = n
			}
			if strings.HasSuffix(strings.TrimSuffix(e.Name(), ".up.sql"), "_"+name) {
				return "", fmt.Errorf("a migration named %q already exists: %s", name, e.Name())
			}
		}
	}
	next++
	base := filepath.Join(dir, fmt.Sprintf("%04d_%s", next, name))
	head := "-- " + filepath.Base(base) + "\n-- ADR: docs/adr/XXXX-<title>.md (required: design v1 is frozen)\n"
	up, down := head+"\n", head+"-- Revert everything the .up.sql does, with IF EXISTS so a re-run is safe.\n"
	if store == "pg" {
		up += "-- Runs in one transaction. Never edit a migration once it has been applied anywhere.\n"
	} else {
		up += "-- ClickHouse DDL is not transactional: keep each statement idempotent (IF NOT EXISTS).\n"
	}
	for _, f := range []struct{ path, body string }{{base + ".up.sql", up}, {base + ".down.sql", down}} {
		file, err := os.OpenFile(f.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // migration sources are committed files, readable by tooling and CI
		if err != nil {
			return "", err
		}
		_, werr := file.WriteString(f.body)
		if cerr := file.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return "", werr
		}
	}
	return base, nil
}

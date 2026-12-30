package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := newKernel(&out, &errOut).Run(context.Background(), args)
	return out.String(), errOut.String(), code
}

func TestListShowsCommands(t *testing.T) {
	out, _, code := run(t, "list")
	for _, want := range []string{"migrate", "migrate:status", "migrate:rollback", "make:migration", "db:check"} {
		if !strings.Contains(out, want) {
			t.Errorf("list misses %q", want)
		}
	}
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestMigrateRefusesHostedSupabase(t *testing.T) {
	_, errOut, code := run(t, "migrate", "--store", "pg", "--dsn", "postgres://u:p@db.abcd.supabase.co:5432/postgres")
	if code == 0 || !strings.Contains(errOut, "hosted Supabase") {
		t.Fatalf("expected refusal, got %d %q", code, errOut)
	}
	_, errOut, code = run(t, "migrate:status", "--store", "pg", "--dsn", "postgres://u:p@aws-0-eu.pooler.supabase.com:6543/postgres")
	if code == 0 || !strings.Contains(errOut, "hosted Supabase") {
		t.Fatalf("status must refuse too, got %d %q", code, errOut)
	}
}

func TestMigrateNeedsExplicitTarget(t *testing.T) {
	t.Setenv("MIGRATE_DSN", "")
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/x")
	_, errOut, code := run(t, "migrate", "--store", "pg")
	if code == 0 || !strings.Contains(errOut, "DATABASE_URL is ignored") {
		t.Fatalf("got %d %q", code, errOut)
	}
}

func TestMigrateProductionNeedsForce(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	_, errOut, code := run(t, "migrate", "--store", "pg", "--dsn", "postgres://u:p@127.0.0.1:1/x")
	if code == 0 || !strings.Contains(errOut, "--force") {
		t.Fatalf("got %d %q", code, errOut)
	}
}

func TestRollbackNeedsOneStore(t *testing.T) {
	_, errOut, code := run(t, "migrate:rollback", "--dsn", "postgres://u:p@127.0.0.1:1/x")
	if code == 0 || !strings.Contains(errOut, "one store") {
		t.Fatalf("got %d %q", code, errOut)
	}
}

func TestMakeMigrationNumbersAfterFrozen(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "database", "migrations", "postgres")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"0016_cdc_support.up.sql", "0016_cdc_support.down.sql"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, errOut, code := run(t, "make:migration", "--store", "pg", "--root", root, "debezium_select_policies"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, f := range []string{"0017_debezium_select_policies.up.sql", "0017_debezium_select_policies.down.sql"} {
		b, err := os.ReadFile(filepath.Join(dir, f)) //nolint:gosec // file inside t.TempDir created by this test
		if err != nil || !strings.Contains(string(b), "ADR") {
			t.Fatalf("%s: %v %q", f, err, b)
		}
	}
	if _, _, code := run(t, "make:migration", "--store", "pg", "--root", root, "debezium_select_policies"); code == 0 {
		t.Fatal("duplicate name must fail")
	}
	if _, _, code := run(t, "make:migration", "--store", "pg", "--root", root, "Bad-Name"); code == 0 {
		t.Fatal("bad name must fail")
	}
	chDir := filepath.Join(root, "database", "migrations", "clickhouse")
	if err := os.MkdirAll(chDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, _, code := run(t, "make:migration", "--store", "ch", "--root", root, "kpi_rollup"); code != 0 {
		t.Fatal("ch make failed")
	}
	if _, err := os.Stat(filepath.Join(chDir, "0010_kpi_rollup.up.sql")); err != nil {
		t.Fatal(err)
	}
}

func TestEmbeddedSetsAreTheFrozenOnes(t *testing.T) {
	pg, err := loadCount("pg")
	// The frozen v1 sets are always embedded; post-freeze migrations (each
	// with its ADR, e.g. PG 0017 / ADR-0006) come on top of them.
	if err != nil || pg < frozen["pg"] {
		t.Fatalf("postgres migrations embedded = %d (%v), want at least %d", pg, err, frozen["pg"])
	}
	ch, err := loadCount("ch")
	if err != nil || ch < frozen["ch"] {
		t.Fatalf("clickhouse migrations embedded = %d (%v), want at least %d", ch, err, frozen["ch"])
	}
}

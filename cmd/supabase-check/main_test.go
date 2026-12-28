package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/altamkeen/myco/internal/orm"
)

// TestSmokeCurrenciesReadable is the first end-to-end smoke test: it opens a
// real pgx connection (through the ORM pool) and reads the reference currencies
// seeded by migration 0002. It skips when TEST_DATABASE_URL is not set.
func TestSmokeCurrenciesReadable(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping Postgres smoke test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := orm.Open(ctx, dsn, 2, 1, time.Minute)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(ctx, `SELECT code FROM currencies ORDER BY code`)
	if err != nil {
		t.Fatalf("query currencies: %v", err)
	}
	defer func() { _ = rows.Close() }()

	got := make(map[string]bool)
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			t.Fatalf("scan currency code: %v", err)
		}
		got[code] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate currencies: %v", err)
	}

	for _, want := range []string{"SAR", "YER", "USD"} {
		if !got[want] {
			t.Errorf("currencies missing %s (got %v)", want, got)
		}
	}
}

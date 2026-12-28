// Package migrator applies versioned SQL migrations to PostgreSQL (OLTP) and
// ClickHouse (OLAP). Postgres migrations run inside a transaction per file and
// are tracked in schema_migrations (version, batch, name, applied_at).
// ClickHouse DDL is not transactional, so every ClickHouse statement is written
// idempotently (IF NOT EXISTS / OR REPLACE / DROP IF EXISTS) and recorded in
// analytics.schema_migrations after the file succeeds.
package migrator

import (
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

// Migration is one versioned schema change with its up and optional down file.
type Migration struct {
	Version string
	Name    string
	Up      string // path within the fs
	Down    string // path within the fs, or "" when no down file exists
}

// LoadMigrations discovers <version>_<name>.up.sql files in dir, pairs them
// with .down.sql siblings, and returns them in ascending numeric version order.
func LoadMigrations(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("migrator: read %s: %w", dir, err)
	}
	names := make(map[string]struct{})
	for _, e := range entries {
		if !e.IsDir() {
			names[e.Name()] = struct{}{}
		}
	}
	var out []Migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".up.sql")
		version, name, err := parseMigrationName(base)
		if err != nil {
			return nil, fmt.Errorf("migrator: %s/%s: %w", dir, e.Name(), err)
		}
		m := Migration{
			Version: version,
			Name:    name,
			Up:      dir + "/" + e.Name(),
		}
		downName := base + ".down.sql"
		if _, ok := names[downName]; ok {
			m.Down = dir + "/" + downName
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if c := compareVersion(out[i].Version, out[j].Version); c != 0 {
			return c < 0
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// parseMigrationName extracts the version and slug from a file stem such as
// "0001_0002_create_orders" (version 0001_0002, name create_orders) or
// "0003_create_fact_tables" (version 0003, name create_fact_tables).
func parseMigrationName(base string) (version, name string, err error) {
	// Leading numeric segments joined by underscores form the version; the
	// first non-numeric segment starts the name.
	parts := strings.Split(base, "_")
	n := 0
	for n < len(parts) && isAllDigits(parts[n]) && len(parts[n]) > 0 {
		n++
	}
	if n == 0 || n >= len(parts) {
		return "", "", fmt.Errorf("expected <version>_<name>")
	}
	version = strings.Join(parts[:n], "_")
	name = strings.Join(parts[n:], "_")
	if name == "" {
		return "", "", fmt.Errorf("missing name after version")
	}
	return version, name, nil
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// compareVersion orders versions segment by segment, numerically when both
// segments are numeric.
func compareVersion(a, b string) int {
	as := strings.Split(a, "_")
	bs := strings.Split(b, "_")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		ai, aErr := strconv.Atoi(as[i])
		bi, bErr := strconv.Atoi(bs[i])
		if aErr == nil && bErr == nil {
			if ai != bi {
				if ai < bi {
					return -1
				}
				return 1
			}
			continue
		}
		if as[i] < bs[i] {
			return -1
		}
		return 1
	}
	switch {
	case len(as) < len(bs):
		return -1
	case len(as) > len(bs):
		return 1
	}
	return 0
}

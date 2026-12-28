package migrator

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// ClickHouse applies versioned DDL files to the analytical store. The
// connection should point at the "default" database because migration 0001
// creates the analytics database; all statements use fully-qualified names.
type ClickHouse struct {
	conn     driver.Conn
	fs       fs.FS
	dir      string
	database string
}

// NewClickHouse constructs a ClickHouse migrator. database defaults to
// "analytics" when empty.
func NewClickHouse(conn driver.Conn, fsys fs.FS, dir, database string) *ClickHouse {
	if database == "" {
		database = "analytics"
	}
	return &ClickHouse{conn: conn, fs: fsys, dir: dir, database: database}
}

func (m *ClickHouse) table() string { return m.database + ".schema_migrations" }

// EnsureTable creates the tracking table when absent.
func (m *ClickHouse) EnsureTable(ctx context.Context) error {
	q := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		version    String,
		name       String,
		applied_at DateTime DEFAULT now()
	) ENGINE = MergeTree ORDER BY version`, m.table())
	if err := m.conn.Exec(ctx, q); err != nil {
		return fmt.Errorf("migrator(ch): create schema_migrations: %w", err)
	}
	return nil
}

func (m *ClickHouse) applied(ctx context.Context) (map[string]time.Time, error) {
	rows, err := m.conn.Query(ctx, `SELECT version, applied_at FROM `+m.table())
	if err != nil {
		return nil, fmt.Errorf("migrator(ch): query schema_migrations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]time.Time)
	for rows.Next() {
		var version string
		var at time.Time
		if err := rows.Scan(&version, &at); err != nil {
			return nil, fmt.Errorf("migrator(ch): scan schema_migrations: %w", err)
		}
		out[version] = at
	}
	return out, rows.Err()
}

// Up executes every pending ClickHouse migration in version order. Statements
// are idempotent, so a partially applied file can be re-run safely.
func (m *ClickHouse) Up(ctx context.Context) ([]string, error) {
	if err := m.EnsureTable(ctx); err != nil {
		return nil, err
	}
	migrations, err := LoadMigrations(m.fs, m.dir)
	if err != nil {
		return nil, err
	}
	done, err := m.applied(ctx)
	if err != nil {
		return nil, err
	}
	var appliedNow []string
	for _, mig := range migrations {
		if _, ok := done[mig.Version]; ok {
			continue
		}
		body, err := fs.ReadFile(m.fs, mig.Up)
		if err != nil {
			return appliedNow, fmt.Errorf("migrator(ch): read %s: %w", mig.Up, err)
		}
		for _, stmt := range SplitStatements(string(body)) {
			if err := m.conn.Exec(ctx, stmt); err != nil {
				return appliedNow, fmt.Errorf("migrator(ch): %s_%s failed: %w\nstatement: %s", mig.Version, mig.Name, err, snippet(stmt))
			}
		}
		insert := fmt.Sprintf(`INSERT INTO %s (version, name) VALUES ('%s', '%s')`,
			m.table(), chQuote(mig.Version), chQuote(mig.Name))
		if err := m.conn.Exec(ctx, insert); err != nil {
			return appliedNow, fmt.Errorf("migrator(ch): record %s: %w", mig.Version, err)
		}
		appliedNow = append(appliedNow, mig.Version+"_"+mig.Name)
	}
	return appliedNow, nil
}

// Down reverts the given number of most recent ClickHouse migrations in
// reverse version order. ClickHouse DDL is not transactional; each file is
// written with DROP ... IF EXISTS so re-running is safe.
func (m *ClickHouse) Down(ctx context.Context, steps int) ([]string, error) {
	if steps < 1 {
		steps = 1
	}
	if err := m.EnsureTable(ctx); err != nil {
		return nil, err
	}
	migrations, err := LoadMigrations(m.fs, m.dir)
	if err != nil {
		return nil, err
	}
	byVersion := make(map[string]Migration, len(migrations))
	for _, mig := range migrations {
		byVersion[mig.Version] = mig
	}
	done, err := m.applied(ctx)
	if err != nil {
		return nil, err
	}
	var versions []string
	for v := range done {
		versions = append(versions, v)
	}
	sort.Slice(versions, func(i, j int) bool { return compareVersion(versions[i], versions[j]) > 0 })
	if len(versions) > steps {
		versions = versions[:steps]
	}

	var reverted []string
	for _, v := range versions {
		mig, ok := byVersion[v]
		if !ok {
			return reverted, fmt.Errorf("migrator(ch): applied version %s has no migration file", v)
		}
		if mig.Down == "" {
			return reverted, fmt.Errorf("migrator(ch): %s_%s has no down migration", mig.Version, mig.Name)
		}
		body, err := fs.ReadFile(m.fs, mig.Down)
		if err != nil {
			return reverted, fmt.Errorf("migrator(ch): read %s: %w", mig.Down, err)
		}
		for _, stmt := range SplitStatements(string(body)) {
			if err := m.conn.Exec(ctx, stmt); err != nil {
				return reverted, fmt.Errorf("migrator(ch): down %s_%s failed: %w\nstatement: %s", mig.Version, mig.Name, err, snippet(stmt))
			}
		}
		// Lightweight DELETE is synchronous: the row is hidden immediately.
		del := fmt.Sprintf(`DELETE FROM %s WHERE version = '%s'`, m.table(), chQuote(mig.Version))
		if err := m.conn.Exec(ctx, del); err != nil {
			return reverted, fmt.Errorf("migrator(ch): unrecord %s: %w", mig.Version, err)
		}
		reverted = append(reverted, mig.Version+"_"+mig.Name)
	}
	return reverted, nil
}

// Status lists every ClickHouse migration file with its applied state.
func (m *ClickHouse) Status(ctx context.Context) ([]MigrationStatus, error) {
	if err := m.EnsureTable(ctx); err != nil {
		return nil, err
	}
	migrations, err := LoadMigrations(m.fs, m.dir)
	if err != nil {
		return nil, err
	}
	done, err := m.applied(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]MigrationStatus, 0, len(migrations))
	for _, mig := range migrations {
		st := MigrationStatus{Version: mig.Version, Name: mig.Name}
		if at, ok := done[mig.Version]; ok {
			st.Applied = true
			st.AppliedAt = at
			st.Batch = 1
		}
		out = append(out, st)
	}
	return out, nil
}

// chQuote escapes a string literal for ClickHouse SQL.
func chQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return s
}

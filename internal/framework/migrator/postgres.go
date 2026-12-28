package migrator

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Postgres applies OLTP migrations to PostgreSQL 16. Each migration file runs
// in its own transaction together with its goisan_migrations bookkeeping row,
// so a failure leaves the database untouched and the migration unrecorded.
//
// The bookkeeping table itself is created by migration 0001, so nothing is
// written to the database before the first migration runs; status queries on a
// fresh database report every migration as pending.
type Postgres struct {
	db  *sql.DB
	fs  fs.FS
	dir string
}

// NewPostgres constructs a Postgres migrator over the given embedded FS.
func NewPostgres(db *sql.DB, fsys fs.FS, dir string) *Postgres {
	return &Postgres{db: db, fs: fsys, dir: dir}
}

// MigrationStatus describes one migration's state.
type MigrationStatus struct {
	Version   string
	Name      string
	Batch     int
	AppliedAt time.Time
	Applied   bool
}

type appliedRow struct {
	batch     int
	appliedAt time.Time
}

// numericVersion converts a zero-padded file version such as "0001" to the
// bigint key stored in goisan_migrations.version.
func numericVersion(v string) (int64, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("migrator: version %q is not numeric: %w", v, err)
	}
	return n, nil
}

// isUndefinedTable reports whether err is PostgreSQL's 42P01 (relation does
// not exist), which is expected on a database where 0001 has not run yet.
func isUndefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

func (m *Postgres) applied(ctx context.Context) (map[int64]appliedRow, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT version, batch, applied_at FROM goisan_migrations`)
	if err != nil {
		if isUndefinedTable(err) {
			return make(map[int64]appliedRow), nil
		}
		return nil, fmt.Errorf("migrator: query goisan_migrations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64]appliedRow)
	for rows.Next() {
		var version int64
		var a appliedRow
		if err := rows.Scan(&version, &a.batch, &a.appliedAt); err != nil {
			return nil, fmt.Errorf("migrator: scan goisan_migrations: %w", err)
		}
		out[version] = a
	}
	return out, rows.Err()
}

// Up applies every pending migration in version order and returns the
// versions applied. All migrations applied in one Up call share a batch number.
func (m *Postgres) Up(ctx context.Context) ([]string, error) {
	migrations, err := LoadMigrations(m.fs, m.dir)
	if err != nil {
		return nil, err
	}
	done, err := m.applied(ctx)
	if err != nil {
		return nil, err
	}
	nextBatch := 1
	for _, a := range done {
		if a.batch >= nextBatch {
			nextBatch = a.batch + 1
		}
	}

	var appliedNow []string
	for _, mig := range migrations {
		ver, err := numericVersion(mig.Version)
		if err != nil {
			return appliedNow, err
		}
		if _, ok := done[ver]; ok {
			continue
		}
		body, err := fs.ReadFile(m.fs, mig.Up)
		if err != nil {
			return appliedNow, fmt.Errorf("migrator: read %s: %w", mig.Up, err)
		}
		if err := m.applyOne(ctx, mig, ver, string(body), nextBatch); err != nil {
			return appliedNow, err
		}
		appliedNow = append(appliedNow, mig.Version+"_"+mig.Name)
	}
	return appliedNow, nil
}

func (m *Postgres) applyOne(ctx context.Context, mig Migration, ver int64, body string, batch int) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrator: begin tx for %s: %w", mig.Version, err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range SplitStatements(body) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrator: %s_%s failed: %w\nstatement: %s", mig.Version, mig.Name, err, snippet(stmt))
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO goisan_migrations (version, name, batch) VALUES ($1, $2, $3)`,
		ver, mig.Name, batch); err != nil {
		return fmt.Errorf("migrator: record %s: %w", mig.Version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrator: commit %s: %w", mig.Version, err)
	}
	return nil
}

func snippet(s string) string {
	const max = 300
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// Rollback reverts the most recent `batches` batches (at least 1) in reverse
// version order and returns the versions reverted. When no down file exists
// for a migration in the batch, the rollback stops with an error before
// modifying that migration.
func (m *Postgres) Rollback(ctx context.Context, batches int) ([]string, error) {
	if batches < 1 {
		batches = 1
	}
	migrations, err := LoadMigrations(m.fs, m.dir)
	if err != nil {
		return nil, err
	}
	byVersion := make(map[int64]Migration, len(migrations))
	for _, mig := range migrations {
		ver, err := numericVersion(mig.Version)
		if err != nil {
			return nil, err
		}
		byVersion[ver] = mig
	}

	var reverted []string
	for b := 0; b < batches; b++ {
		done, err := m.applied(ctx)
		if err != nil {
			return reverted, err
		}
		if len(done) == 0 {
			break
		}
		lastBatch := 0
		for _, a := range done {
			if a.batch > lastBatch {
				lastBatch = a.batch
			}
		}
		var versions []int64
		for v, a := range done {
			if a.batch == lastBatch {
				versions = append(versions, v)
			}
		}
		sort.Slice(versions, func(i, j int) bool { return versions[i] > versions[j] })
		for _, v := range versions {
			mig, ok := byVersion[v]
			if !ok {
				return reverted, fmt.Errorf("migrator: applied version %d has no migration file", v)
			}
			if mig.Down == "" {
				return reverted, fmt.Errorf("migrator: %s_%s has no down migration", mig.Version, mig.Name)
			}
			body, err := fs.ReadFile(m.fs, mig.Down)
			if err != nil {
				return reverted, fmt.Errorf("migrator: read %s: %w", mig.Down, err)
			}
			if err := m.revertOne(ctx, mig, v, string(body)); err != nil {
				return reverted, err
			}
			reverted = append(reverted, mig.Version+"_"+mig.Name)
		}
	}
	return reverted, nil
}

func (m *Postgres) revertOne(ctx context.Context, mig Migration, ver int64, body string) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrator: begin tx for down %s: %w", mig.Version, err)
	}
	defer func() { _ = tx.Rollback() }()
	// Unrecord first: the down file of 0001 drops goisan_migrations itself.
	// On any failure the surrounding transaction is rolled back.
	if _, err := tx.ExecContext(ctx, `DELETE FROM goisan_migrations WHERE version = $1`, ver); err != nil && !isUndefinedTable(err) {
		return fmt.Errorf("migrator: unrecord %s: %w", mig.Version, err)
	}
	for _, stmt := range SplitStatements(body) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrator: down %s_%s failed: %w\nstatement: %s", mig.Version, mig.Name, err, snippet(stmt))
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrator: commit down %s: %w", mig.Version, err)
	}
	return nil
}

// Status lists every migration file with its applied state, in version order.
func (m *Postgres) Status(ctx context.Context) ([]MigrationStatus, error) {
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
		ver, err := numericVersion(mig.Version)
		if err != nil {
			return nil, err
		}
		if a, ok := done[ver]; ok {
			st.Applied = true
			st.Batch = a.batch
			st.AppliedAt = a.appliedAt
		}
		out = append(out, st)
	}
	return out, nil
}

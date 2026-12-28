// Package orm is a small Eloquent-inspired data mapper for PostgreSQL. It is
// deliberately thin: struct tags map fields to columns, queries are built as
// plain SQL with bound parameters, and complex reads are written as explicit
// SQL in repositories. It targets PostgreSQL (OLTP) only and must never be
// pointed at the analytical store.
package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
)

// ErrNotFound is returned by First, Update, and Delete when no row matches.
var ErrNotFound = errors.New("orm: record not found")

// Executor is the subset of *sql.DB / *sql.Tx the repositories need, so any
// query can join an ongoing transaction.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// DB wraps *sql.DB with transaction helpers. OpenLazy never dials, so tools
// and route registration work without a reachable database.
type DB struct {
	*sql.DB
	dsn string
}

// Open creates a pooled connection to Postgres and verifies it with a ping.
func Open(ctx context.Context, dsn string, maxOpen, maxIdle int, lifetime time.Duration) (*DB, error) {
	db, err := OpenLazy(dsn, maxOpen, maxIdle, lifetime)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("orm: ping postgres: %w", err)
	}
	return db, nil
}

// OpenLazy configures the pool without connecting.
func OpenLazy(dsn string, maxOpen, maxIdle int, lifetime time.Duration) (*DB, error) {
	if dsn == "" {
		return nil, errors.New("orm: empty DATABASE_URL")
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("orm: open postgres: %w", err)
	}
	sqlDB.SetMaxOpenConns(maxOpen)
	sqlDB.SetMaxIdleConns(maxIdle)
	sqlDB.SetConnMaxLifetime(lifetime)
	return &DB{DB: sqlDB, dsn: dsn}, nil
}

// DSN returns the connection string (used by the bulk loader to open a native
// pgx connection for COPY).
func (db *DB) DSN() string { return db.dsn }

// SQLDB exposes the underlying pool.
func (db *DB) SQLDB() *sql.DB { return db.DB }

// Tx is a transaction-bound executor.
type Tx struct {
	*sql.Tx
}

// Transaction runs fn inside a transaction, rolling back on error or panic.
func (db *DB) Transaction(ctx context.Context, fn func(tx *Tx) error) (err error) {
	sqlTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("orm: begin tx: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = sqlTx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = sqlTx.Rollback()
		}
	}()
	if err = fn(&Tx{Tx: sqlTx}); err != nil {
		return err
	}
	if err = sqlTx.Commit(); err != nil {
		return fmt.Errorf("orm: commit tx: %w", err)
	}
	return nil
}

// ExistsQuerier adapts an Executor to the validator's narrow ExistsChecker.
type ExistsQuerier struct {
	exec Executor
}

// NewExistsQuerier wraps exec for validator unique/exists rules.
func NewExistsQuerier(exec Executor) *ExistsQuerier { return &ExistsQuerier{exec: exec} }

// Exists runs "SELECT EXISTS(<query>)" and returns the boolean.
func (q *ExistsQuerier) Exists(ctx context.Context, query string, args ...any) (bool, error) {
	var ok bool
	err := q.exec.QueryRowContext(ctx, "SELECT EXISTS("+query+")", args...).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("orm: exists check: %w", err)
	}
	return ok, nil
}

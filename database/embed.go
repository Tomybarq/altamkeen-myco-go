// Package database embeds the versioned SQL migrations for both stores so the
// binaries (app, goisan, tests) are self-contained.
//
// Ordering rule (docs/04): Postgres migrations run first, then ClickHouse DDL,
// then the ingest pipeline starts, then seeders populate data.
//
// The embedded sets are the frozen design v1 directories (ADR-0005):
// migrations/postgres (0001 to 0016) and migrations/clickhouse (0001 to 0009).
// The older copies in migrations/*.sql and clickhouse/*.sql are pre-freeze
// drafts and are no longer embedded.
package database

import "embed"

// FS holds migrations/postgres/*.sql (PostgreSQL OLTP) and
// migrations/clickhouse/*.sql (ClickHouse OLAP DDL).
//
//go:embed migrations/postgres/*.sql migrations/clickhouse/*.sql
var FS embed.FS

// PostgresDir is the directory in FS holding Postgres migrations.
const PostgresDir = "migrations/postgres"

// ClickHouseDir is the directory in FS holding ClickHouse migrations.
const ClickHouseDir = "migrations/clickhouse"

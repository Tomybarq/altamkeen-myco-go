// Package database embeds the versioned SQL migrations for both stores so the
// binaries (app, goisan, tests) are self-contained.
//
// Ordering rule (docs/04): Postgres migrations run first, then ClickHouse DDL,
// then the ingest pipeline starts, then seeders populate data.
package database

import "embed"

// FS holds migrations/*.sql (PostgreSQL OLTP) and clickhouse/*.sql
// (ClickHouse OLAP DDL).
//
//go:embed migrations/*.sql clickhouse/*.sql
var FS embed.FS

// PostgresDir is the directory in FS holding Postgres migrations.
const PostgresDir = "migrations"

// ClickHouseDir is the directory in FS holding ClickHouse migrations.
const ClickHouseDir = "clickhouse"

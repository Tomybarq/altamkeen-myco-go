# DB design v1: FROZEN (Gate C approved, Dec 27, 2026)

Scope of the freeze:
- Postgres migrations 0001 to 0016 (database/migrations/postgres)
- ClickHouse migrations 0001 to 0008 (database/migrations/clickhouse)
- Event contracts v1 (contracts/events/*.v1.schema.json)
- CDC publication `altamkeen_cdc` column lists (PDPL boundary)

Rules after the freeze:
1. Never edit a frozen migration file. Every change is a new numbered migration (0017+ / CH 0009+).
2. Every change carries a short decision record in docs/adr/ (problem, options, decision, impact on CDC/ClickHouse).
3. Columns on published tables follow expand/contract (docs/04-ingest-pipeline.ar.md, section 2).
4. Breaking event changes = a new contract version (v2), the ingester keeps reading v1.
5. Gate D findings that need schema changes are proposed as 0017+ with benchmark evidence.

Approved Section 3 changes folded into v1: PG 0016; deterministic outbox event_id (UUIDv5);
flat event payloads; CH 0004 (event_date defaults, dedup window, PII removed from fact_audit); CH 0008.

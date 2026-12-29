# ADR-0003: OLTP tenant layer, bond repositories and outbox event ids

Status: accepted (Section 5 part 2). No migration change.

## Decision
1. Every association request runs in orm.DB.TenantTx(ctx, associationID, fn):
   one transaction that first runs SELECT set_config('app.association_id', $1, true).
   The value is transaction-local, so it never leaks across pooled connections.
   The pool logs in as app_rw; RLS fails closed when the GUC is unset.
2. Operator requests use a separate app_platform pool and PlatformTx; every
   platform write also writes audit_logs (actor_scope = platform).
3. OLTP repositories (app/repositories/postgres) do bounded, index-driven reads only:
   PK, bonds_assoc_number_uq, keyset on bonds_list_idx, bonds_donor_idx,
   bond_items_line_uq, and IN-lists of at most 100 ids for labels. No aggregation.
4. Issue and Pay write the outbox in the same transaction as the business row:
   bond.issued; bond.paid + payment.succeeded. Payloads are the flat v1
   contracts in contracts/events/*.v1.schema.json.
5. Outbox event_id = UUIDv5(EventNamespace, "{aggregate}:{id}:{discriminator}"),
   namespace 3b6f2a51-7c1e-4d8a-9f40-5e2c8b1a6d73, discriminator = event_type for
   bonds and payment status for payments. The backfill tool must use the same
   namespace. Changing it breaks de-duplication between live and backfilled events.
6. tests/boundary_test.go enforces: OLTP never imports analytics or ClickHouse;
   analytics never imports the ORM, repositories or pgx; any *dashboard* package
   imports none of the ORM, repositories, pgx or database/sql.

## Consequences
- bench/postgres/write_issue_and_pay.sql writes a reduced payload and no bond.paid;
  it measures the write path only and is not a contract reference.
- Gapless numbering holds a row lock on bond_number_sequences per association for the
  issuing transaction; keep that transaction short (no network calls inside it).

-- Bond page: one bond by id (PK + RLS). -D nbonds=<N>
\set bid random(1, :nbonds)
\set h (:bid * 2654435761) % 1000003
\set aid 1 + ((:h % 1000) * (:h % 1000)) / 20000
BEGIN;
SELECT set_config('app.association_id', :aid::text, true);
SELECT id, bond_number, status, amount_minor, currency, issued_at, paid_at FROM donation_bonds WHERE association_id = :aid AND id = :bid;
END;

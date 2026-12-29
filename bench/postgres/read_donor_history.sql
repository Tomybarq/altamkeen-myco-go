-- Donor profile: latest 20 bonds of one donor (bonds_donor_idx). -D nbonds=<N> -D dpa=<donors per association>
\set bid random(1, :nbonds)
\set h (:bid * 2654435761) % 1000003
\set aid 1 + ((:h % 1000) * (:h % 1000)) / 20000
\set dh (:bid * 40503) % 1000003
\set did (:aid - 1) * :dpa + 1 + :dh % :dpa
BEGIN;
SELECT set_config('app.association_id', :aid::text, true);
SELECT id, bond_number, status, amount_minor, currency, issued_at FROM donation_bonds WHERE association_id = :aid AND donor_id = :did ORDER BY issued_at DESC LIMIT 20;
END;

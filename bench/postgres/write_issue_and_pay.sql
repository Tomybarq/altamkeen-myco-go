-- Donation flow: issue a bond (gapless number + outbox), then pay it (payment + outbox). Two transactions.
-- Same association skew as the data. -D dpa=<donors per association>
\set h random(0, 999)
\set aid 1 + (:h * :h) / 20000
\set did (:aid - 1) * :dpa + random(1, :dpa)
\set cause (:aid - 1) * 20 + random(1, 20)
\set amt 1000 * random(1, 500)
BEGIN;
SELECT set_config('app.association_id', :aid::text, true);
INSERT INTO donation_bonds (public_id, association_id, donor_id, cause_id, bond_number, channel, amount_minor, currency) VALUES (gen_random_uuid(), :aid, :did, :cause, next_bond_number(:aid), 'web', :amt, CASE WHEN :aid % 10 = 0 THEN 'YER' ELSE 'SAR' END) RETURNING id AS new_bid \gset
INSERT INTO outbox_events (event_id, association_id, aggregate_type, aggregate_id, event_type, payload) VALUES (gen_random_uuid(), :aid, 'bond', :new_bid, 'bond.issued', '{"schema_version": 1}');
COMMIT;
BEGIN;
SELECT set_config('app.association_id', :aid::text, true);
UPDATE donation_bonds SET status = 'paid', paid_at = now() WHERE association_id = :aid AND id = :new_bid;
INSERT INTO payments (public_id, association_id, bond_id, kind, method, provider, provider_ref, status, amount_minor, currency) VALUES (gen_random_uuid(), :aid, :new_bid, 'charge', 'mada', 'moyasar', 'tx_bench_' || :new_bid, 'succeeded', :amt, CASE WHEN :aid % 10 = 0 THEN 'YER' ELSE 'SAR' END);
INSERT INTO outbox_events (event_id, association_id, aggregate_type, aggregate_id, event_type, payload) VALUES (gen_random_uuid(), :aid, 'payment', :new_bid, 'payment.succeeded', '{"schema_version": 1}');
COMMIT;

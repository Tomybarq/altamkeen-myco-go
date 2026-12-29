-- Re-sync identity sequences after OVERRIDING SYSTEM VALUE, re-enable triggers, refresh statistics.
\set ON_ERROR_STOP on
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['associations','users','donation_causes','commission_plans','marketers','donors',
                           'donation_bonds','payments','refunds','commission_entries']
  LOOP
    EXECUTE format('SELECT setval(pg_get_serial_sequence(%L, ''id''), (SELECT max(id) FROM %I))', t, t);
  END LOOP;
END $$;
ALTER TABLE bond_items ENABLE TRIGGER bond_items_balance;
DROP TABLE IF EXISTS seed.tmp_bonds;
VACUUM (ANALYZE) donation_bonds;
VACUUM (ANALYZE) bond_items;
VACUUM (ANALYZE) payments;
VACUUM (ANALYZE) refunds;
VACUUM (ANALYZE) commission_entries;
VACUUM (ANALYZE) audit_logs;
VACUUM (ANALYZE) bond_number_sequences;

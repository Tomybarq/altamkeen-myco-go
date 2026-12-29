DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'users','donors','donor_contacts','data_processing_consents','donation_causes',
    'commission_plans','marketer_associations','bond_number_sequences','donation_bonds',
    'bond_items','payments','refunds','commission_entries','audit_logs','idempotency_keys',
    'outbox_events','associations','archive_catalog']
  LOOP
    EXECUTE format('DROP POLICY IF EXISTS assoc_isolation ON %I', t);
    EXECUTE format('DROP POLICY IF EXISTS platform_access ON %I', t);
    EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', t);
  END LOOP;
END $$;
DROP POLICY IF EXISTS assoc_read ON marketers;
DROP POLICY IF EXISTS assoc_write ON marketers;
DROP POLICY IF EXISTS assoc_update ON marketers;
DROP POLICY IF EXISTS platform_access ON marketers;
ALTER TABLE marketers DISABLE ROW LEVEL SECURITY;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM app_rw, app_platform;

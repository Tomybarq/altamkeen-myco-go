-- 0015: privileges and Row-Level Security.
-- app_rw       = association-scoped requests (RLS: association_id = app.association_id)
-- app_platform = Bayt Al-Tamkeen operator requests (separate pool, every action audited)
-- No ALTER DEFAULT PRIVILEGES for app roles: every grant is explicit, and partitions
-- inherit nothing, so rows are reachable only through parents where RLS applies.

-- Reference data
GRANT SELECT ON currencies TO app_rw, app_platform;

-- Read/write tables (no DELETE for app_rw anywhere; financial rows are never deleted)
GRANT SELECT, INSERT, UPDATE ON
  associations, users, donors, donor_contacts, donation_causes, marketers, commission_plans,
  marketer_associations, bond_number_sequences, donation_bonds, payments, refunds, commission_entries
TO app_rw, app_platform;

-- Append-only / restricted
GRANT SELECT, INSERT ON bond_items, audit_logs TO app_rw, app_platform;
GRANT SELECT, INSERT ON data_processing_consents TO app_rw, app_platform;
GRANT UPDATE (revoked_at) ON data_processing_consents TO app_rw, app_platform;
GRANT INSERT ON outbox_events TO app_rw, app_platform;               -- read only through WAL/CDC
GRANT SELECT, INSERT, UPDATE, DELETE ON idempotency_keys, personal_access_tokens TO app_rw, app_platform;
GRANT SELECT, INSERT ON failed_jobs TO app_rw;
GRANT SELECT, INSERT, DELETE ON failed_jobs TO app_platform;
GRANT DELETE ON donor_contacts TO app_platform;                       -- PDPL erasure job only
GRANT SELECT, INSERT, UPDATE ON archive_catalog TO app_platform;      -- no app_rw access at all

-- RLS: standard association-scoped tables
DO $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY ARRAY[
    'users','donors','donor_contacts','data_processing_consents','donation_causes',
    'commission_plans','marketer_associations','bond_number_sequences','donation_bonds',
    'bond_items','payments','refunds','commission_entries','audit_logs','idempotency_keys',
    'outbox_events']
  LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format(
      'CREATE POLICY assoc_isolation ON %I FOR ALL TO app_rw
         USING (association_id = (SELECT app_current_association()))
         WITH CHECK (association_id = (SELECT app_current_association()))', t);
    EXECUTE format(
      'CREATE POLICY platform_access ON %I FOR ALL TO app_platform USING (true) WITH CHECK (true)', t);
  END LOOP;
END $$;

-- associations: an association sees and edits only itself
ALTER TABLE associations ENABLE ROW LEVEL SECURITY;
CREATE POLICY assoc_isolation ON associations FOR ALL TO app_rw
  USING (id = (SELECT app_current_association()))
  WITH CHECK (id = (SELECT app_current_association()));
CREATE POLICY platform_access ON associations FOR ALL TO app_platform USING (true) WITH CHECK (true);

-- marketers: own marketers, plus platform marketers linked to this association
ALTER TABLE marketers ENABLE ROW LEVEL SECURITY;
CREATE POLICY assoc_read ON marketers FOR SELECT TO app_rw
  USING (
    association_id = (SELECT app_current_association())
    OR EXISTS (SELECT 1 FROM marketer_associations ma
                WHERE ma.marketer_id = marketers.id
                  AND ma.association_id = (SELECT app_current_association())));
CREATE POLICY assoc_write ON marketers FOR INSERT TO app_rw
  WITH CHECK (association_id = (SELECT app_current_association()));
CREATE POLICY assoc_update ON marketers FOR UPDATE TO app_rw
  USING (association_id = (SELECT app_current_association()))
  WITH CHECK (association_id = (SELECT app_current_association()));
CREATE POLICY platform_access ON marketers FOR ALL TO app_platform USING (true) WITH CHECK (true);

-- archive_catalog: platform only
ALTER TABLE archive_catalog ENABLE ROW LEVEL SECURITY;
CREATE POLICY platform_access ON archive_catalog FOR ALL TO app_platform USING (true) WITH CHECK (true);

DELETE FROM partman.part_config WHERE parent_table IN ('public.outbox_events','public.audit_logs');
DROP TABLE IF EXISTS audit_logs CASCADE;
DROP TABLE IF EXISTS outbox_events CASCADE;
DROP TABLE IF EXISTS partman.template_public_audit_logs;
DROP TABLE IF EXISTS partman.template_public_outbox_events;

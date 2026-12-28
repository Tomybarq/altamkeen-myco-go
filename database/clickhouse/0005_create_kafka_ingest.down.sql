DROP VIEW IF EXISTS analytics.mv_ingest_audit_logs;
DROP VIEW IF EXISTS analytics.mv_dlq_audit_logs;
DROP TABLE IF EXISTS analytics.kafka_audit_logs;

DROP VIEW IF EXISTS analytics.mv_ingest_outbox_events;
DROP VIEW IF EXISTS analytics.mv_dlq_outbox_events;
DROP TABLE IF EXISTS analytics.kafka_outbox_events;

DROP VIEW IF EXISTS analytics.mv_ingest_commission_entries;
DROP VIEW IF EXISTS analytics.mv_dlq_commission_entries;
DROP TABLE IF EXISTS analytics.kafka_commission_entries;

DROP VIEW IF EXISTS analytics.mv_ingest_refunds;
DROP VIEW IF EXISTS analytics.mv_dlq_refunds;
DROP TABLE IF EXISTS analytics.kafka_refunds;

DROP VIEW IF EXISTS analytics.mv_ingest_payments;
DROP VIEW IF EXISTS analytics.mv_dlq_payments;
DROP TABLE IF EXISTS analytics.kafka_payments;

DROP VIEW IF EXISTS analytics.mv_ingest_bond_items;
DROP VIEW IF EXISTS analytics.mv_dlq_bond_items;
DROP TABLE IF EXISTS analytics.kafka_bond_items;

DROP VIEW IF EXISTS analytics.mv_ingest_donation_bonds;
DROP VIEW IF EXISTS analytics.mv_dlq_donation_bonds;
DROP TABLE IF EXISTS analytics.kafka_donation_bonds;

DROP VIEW IF EXISTS analytics.mv_ingest_marketers;
DROP VIEW IF EXISTS analytics.mv_dlq_marketers;
DROP TABLE IF EXISTS analytics.kafka_marketers;

DROP VIEW IF EXISTS analytics.mv_ingest_donation_causes;
DROP VIEW IF EXISTS analytics.mv_dlq_donation_causes;
DROP TABLE IF EXISTS analytics.kafka_donation_causes;

DROP VIEW IF EXISTS analytics.mv_ingest_donors;
DROP VIEW IF EXISTS analytics.mv_dlq_donors;
DROP TABLE IF EXISTS analytics.kafka_donors;

DROP VIEW IF EXISTS analytics.mv_ingest_associations;
DROP VIEW IF EXISTS analytics.mv_dlq_associations;
DROP TABLE IF EXISTS analytics.kafka_associations;

DROP TABLE IF EXISTS analytics.ingest_dlq;

DROP PUBLICATION IF EXISTS altamkeen_cdc;
-- The replication slot is owned by Debezium; drop it explicitly when decommissioning:
--   SELECT pg_drop_replication_slot('altamkeen_cdc');
DROP TABLE IF EXISTS etl_cursors;
DROP TABLE IF EXISTS debezium_signal;
DROP TABLE IF EXISTS debezium_heartbeat;

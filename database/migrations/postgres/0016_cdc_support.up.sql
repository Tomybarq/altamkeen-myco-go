-- 0016: CDC support (Section 3): heartbeat, signal table, ETL cursors, publication with PDPL column lists.
-- Requires postgresql.conf: wal_level = logical (deploy/postgres/postgresql.cdc.conf).

CREATE TABLE debezium_heartbeat (
  id  smallint    PRIMARY KEY CHECK (id = 1),
  ts  timestamptz NOT NULL
);
INSERT INTO debezium_heartbeat (id, ts) VALUES (1, now());

-- Debezium signalling (incremental snapshots = backfill / drift repair). Rows are inserted by ops via app_platform.
CREATE TABLE debezium_signal (
  id    text PRIMARY KEY,
  type  text NOT NULL,
  data  text
);

-- Watermarks for batch jobs (FX load, backfills). Platform-only operational table.
CREATE TABLE etl_cursors (
  job         text        PRIMARY KEY,
  cursor      jsonb       NOT NULL,
  status      text        NOT NULL DEFAULT 'idle' CHECK (status IN ('idle','running','failed','done')),
  last_error  text,
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER etl_cursors_updated_at BEFORE UPDATE ON etl_cursors
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Column lists keep personal data out of Kafka and ClickHouse entirely (PDPL):
-- no names, contacts, CR numbers, IPs, user agents, audit diffs or refund notes leave Postgres.
-- Every list includes the replica identity (primary key) so UPDATE/DELETE can be published.
CREATE PUBLICATION altamkeen_cdc FOR TABLE
  associations       (id, code, name_ar, default_currency, timezone, status, created_at, updated_at, deleted_at),
  donation_causes    (id, association_id, title_ar, title_en, category, target_amount_minor, currency,
                      status, starts_at, ends_at, updated_at, deleted_at),
  marketers          (id, association_id, status, created_at, updated_at, deleted_at),
  donors             (id, association_id, donor_type, country, city, is_anonymous, kyc_level,
                      acquisition_channel, erased_at, created_at, updated_at, deleted_at),
  donation_bonds     (id, association_id, donor_id, cause_id, marketer_id, bond_number, channel, amount_minor,
                      currency, status, issued_at, paid_at, cancelled_at, refunded_at, updated_at),
  payments           (id, created_at, association_id, bond_id, kind, parent_payment_id, method, provider,
                      status, amount_minor, currency, failure_code, updated_at),
  commission_entries (id, association_id, marketer_id, bond_id, plan_id, rate_bps, base_amount_minor,
                      amount_minor, currency, status, accrued_at, settled_at, cancelled_at, updated_at),
  refunds            (id, association_id, bond_id, reason_code, amount_minor, currency, status,
                      requested_at, processed_at, updated_at),
  audit_logs         (id, created_at, association_id, actor_user_id, actor_scope, on_behalf_of_association_id,
                      action, subject_type, subject_id, request_id),
  outbox_events,
  debezium_heartbeat,
  debezium_signal
WITH (publish = 'insert, update, delete', publish_via_partition_root = true);

GRANT SELECT ON associations, donation_causes, marketers, donors, donation_bonds, payments,
                commission_entries, refunds, audit_logs, outbox_events, debezium_heartbeat, debezium_signal
  TO debezium_repl;
GRANT INSERT, UPDATE ON debezium_heartbeat TO debezium_repl;
GRANT SELECT, INSERT, DELETE ON debezium_signal TO app_platform;
GRANT SELECT, INSERT, UPDATE ON etl_cursors TO app_platform;

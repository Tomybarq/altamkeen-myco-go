-- 0013: archive catalog (Parquet exports in WORM object storage). Survives partition DETACH/DROP.
CREATE TABLE archive_catalog (
  id                    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  association_id        bigint      REFERENCES associations(id) ON DELETE RESTRICT,  -- NULL = whole partition
  table_name            text        NOT NULL CHECK (table_name IN
                          ('payments','donation_bonds','bond_items','refunds','commission_entries','audit_logs')),
  partition_name        text,
  partition_range       daterange   NOT NULL CHECK (NOT isempty(partition_range)),
  parquet_path          text        NOT NULL,
  parquet_size_bytes    bigint      NOT NULL CHECK (parquet_size_bytes > 0),
  row_count             bigint      NOT NULL CHECK (row_count >= 0),
  checksum_sha256       bytea       NOT NULL CHECK (length(checksum_sha256) = 32),
  object_lock_until     timestamptz,                               -- WORM retention on the object
  archived_at           timestamptz NOT NULL DEFAULT now(),
  verified_at           timestamptz,                               -- read-back + row_count + checksum OK
  restore_status        text        NOT NULL DEFAULT 'not_requested'
                          CHECK (restore_status IN ('not_requested','requested','in_progress','restored')),
  restore_requested_at  timestamptz,
  restore_requested_by  bigint      REFERENCES users(id) ON DELETE RESTRICT,
  CONSTRAINT archive_unique UNIQUE NULLS NOT DISTINCT (table_name, partition_range, association_id),
  CONSTRAINT archive_restore_ck CHECK (
    restore_status = 'not_requested' OR (restore_requested_at IS NOT NULL AND restore_requested_by IS NOT NULL))
);
CREATE INDEX archive_lookup_idx ON archive_catalog (table_name, partition_range);
-- Rule enforced by the archiver: a detached partition is dropped only when a row here has verified_at set.

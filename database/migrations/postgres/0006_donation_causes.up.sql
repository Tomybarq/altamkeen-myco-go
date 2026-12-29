-- 0006: donation causes / projects (أوجه التبرع)
CREATE TABLE donation_causes (
  id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id            uuid        NOT NULL UNIQUE,
  association_id       bigint      NOT NULL REFERENCES associations(id) ON DELETE RESTRICT,
  title_ar             text        NOT NULL,
  title_en             text,
  description          text,
  category             text        NOT NULL,
  target_amount_minor  bigint      CHECK (target_amount_minor > 0),   -- NULL = open-ended
  currency             char(3)     NOT NULL REFERENCES currencies(code),
  status               text        NOT NULL DEFAULT 'active' CHECK (status IN ('active','closed','archived')),
  starts_at            timestamptz,
  ends_at              timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  deleted_at           timestamptz,
  CONSTRAINT causes_assoc_id_uq UNIQUE (association_id, id),
  CONSTRAINT causes_window_ck CHECK (ends_at IS NULL OR starts_at IS NULL OR ends_at > starts_at)
);
-- Collected-so-far / progress bars are aggregates => served by ClickHouse (Q2), never SUM() here.
CREATE INDEX causes_catalog_idx ON donation_causes (association_id, status, category, id)
  INCLUDE (title_ar, title_en, target_amount_minor, currency)
  WHERE deleted_at IS NULL;
CREATE TRIGGER causes_updated_at BEFORE UPDATE ON donation_causes
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

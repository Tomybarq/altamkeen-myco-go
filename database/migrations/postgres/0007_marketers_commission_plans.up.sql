-- 0007: marketers (platform-wide or association-owned), commission plans, marketer<->association links
CREATE TABLE marketers (
  id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id       uuid        NOT NULL UNIQUE,
  association_id  bigint      REFERENCES associations(id) ON DELETE RESTRICT,  -- NULL = platform marketer
  full_name       text        NOT NULL,
  phone           text        CHECK (phone ~ '^\+[1-9][0-9]{6,14}$'),
  email           citext,
  status          text        NOT NULL DEFAULT 'active' CHECK (status IN ('active','suspended','terminated')),
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  deleted_at      timestamptz,
  CONSTRAINT marketers_contact_ck CHECK (phone IS NOT NULL OR email IS NOT NULL)
);
CREATE UNIQUE INDEX marketers_phone_uq ON marketers (phone) WHERE deleted_at IS NULL AND phone IS NOT NULL;
CREATE UNIQUE INDEX marketers_email_uq ON marketers (email) WHERE deleted_at IS NULL AND email IS NOT NULL;
CREATE INDEX marketers_assoc_idx ON marketers (association_id) WHERE association_id IS NOT NULL;
CREATE TRIGGER marketers_updated_at BEFORE UPDATE ON marketers
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE commission_plans (
  id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  association_id  bigint      NOT NULL REFERENCES associations(id) ON DELETE RESTRICT,
  name            text        NOT NULL,
  rate_bps        integer     NOT NULL CHECK (rate_bps BETWEEN 0 AND 10000),   -- 250 = 2.5%
  effective_from  timestamptz NOT NULL,
  effective_to    timestamptz,
  status          text        NOT NULL DEFAULT 'active' CHECK (status IN ('draft','active','retired')),
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT commission_plans_assoc_id_uq UNIQUE (association_id, id),
  CONSTRAINT commission_plans_window_ck CHECK (effective_to IS NULL OR effective_to > effective_from),
  CONSTRAINT commission_plans_no_overlap EXCLUDE USING gist (
    association_id WITH =, name WITH =,
    tstzrange(effective_from, effective_to, '[)') WITH &&) WHERE (status <> 'retired')
);
CREATE TRIGGER commission_plans_updated_at BEFORE UPDATE ON commission_plans
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Effective rate = commission_rate_bps (override) if set, else the plan's rate_bps.
CREATE TABLE marketer_associations (
  marketer_id          bigint      NOT NULL REFERENCES marketers(id) ON DELETE RESTRICT,
  association_id       bigint      NOT NULL REFERENCES associations(id) ON DELETE RESTRICT,
  commission_plan_id   bigint,
  commission_rate_bps  integer     CHECK (commission_rate_bps BETWEEN 0 AND 10000),
  active_from          timestamptz NOT NULL,
  active_to            timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (marketer_id, association_id, active_from),
  CONSTRAINT ma_plan_fk FOREIGN KEY (association_id, commission_plan_id)
    REFERENCES commission_plans (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT ma_rate_source_ck CHECK (commission_plan_id IS NOT NULL OR commission_rate_bps IS NOT NULL),
  CONSTRAINT ma_window_ck CHECK (active_to IS NULL OR active_to > active_from),
  CONSTRAINT ma_no_overlap EXCLUDE USING gist (
    marketer_id WITH =, association_id WITH =,
    tstzrange(active_from, active_to, '[)') WITH &&)
);
CREATE INDEX ma_assoc_idx ON marketer_associations (association_id, marketer_id);
CREATE TRIGGER ma_updated_at BEFORE UPDATE ON marketer_associations
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

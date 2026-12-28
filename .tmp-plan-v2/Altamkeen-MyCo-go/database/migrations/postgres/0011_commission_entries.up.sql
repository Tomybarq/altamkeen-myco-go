-- 0011: commission ledger (one accrual per bond per marketer)
CREATE TABLE commission_entries (
  id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id          uuid        NOT NULL UNIQUE,
  association_id     bigint      NOT NULL,
  marketer_id        bigint      NOT NULL REFERENCES marketers(id) ON DELETE RESTRICT,
  bond_id            bigint      NOT NULL,
  plan_id            bigint,
  rate_bps           integer     NOT NULL CHECK (rate_bps BETWEEN 0 AND 10000),   -- snapshot at accrual
  base_amount_minor  bigint      NOT NULL CHECK (base_amount_minor > 0),
  amount_minor       bigint      NOT NULL CHECK (amount_minor >= 0),
  currency           char(3)     NOT NULL REFERENCES currencies(code),
  status             text        NOT NULL DEFAULT 'accrued' CHECK (status IN ('accrued','settled','cancelled')),
  accrued_at         timestamptz NOT NULL DEFAULT now(),
  settled_at         timestamptz,
  cancelled_at       timestamptz,
  settlement_ref     text,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ce_bond_marketer_uq UNIQUE (association_id, bond_id, marketer_id),
  CONSTRAINT ce_bond_fk FOREIGN KEY (association_id, bond_id)
    REFERENCES donation_bonds (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT ce_plan_fk FOREIGN KEY (association_id, plan_id)
    REFERENCES commission_plans (association_id, id) ON DELETE RESTRICT,
  -- Rounding policy: floor (integer division), in the association's favour.
  CONSTRAINT ce_amount_ck    CHECK (amount_minor = (base_amount_minor * rate_bps) / 10000),
  CONSTRAINT ce_settled_ck   CHECK (status <> 'settled'   OR (settled_at IS NOT NULL AND settlement_ref IS NOT NULL)),
  CONSTRAINT ce_cancelled_ck CHECK (status <> 'cancelled' OR cancelled_at IS NOT NULL)
);
-- Serves the settlement batch (keyset over a marketer's accrued entries). Performance REPORTS go to ClickHouse (Q9).
CREATE INDEX ce_marketer_status_idx ON commission_entries (marketer_id, status, accrued_at);
CREATE TRIGGER ce_updated_at BEFORE UPDATE ON commission_entries
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

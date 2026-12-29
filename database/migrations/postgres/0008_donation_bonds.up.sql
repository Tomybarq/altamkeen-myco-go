-- 0008: donation bonds (central financial entity), bond items, gapless numbering, immutability
CREATE TABLE bond_number_sequences (
  association_id  bigint PRIMARY KEY REFERENCES associations(id) ON DELETE RESTRICT,
  last_value      bigint NOT NULL DEFAULT 0 CHECK (last_value >= 0)
);

-- Gapless per association: the counter row is updated inside the issuing transaction,
-- so a rollback also rolls the number back (unlike a SEQUENCE).
CREATE OR REPLACE FUNCTION next_bond_number(p_association_id bigint) RETURNS text
LANGUAGE plpgsql AS $$
DECLARE
  v_seq  bigint;
  v_code text;
BEGIN
  INSERT INTO bond_number_sequences AS s (association_id, last_value)
  VALUES (p_association_id, 1)
  ON CONFLICT (association_id) DO UPDATE SET last_value = s.last_value + 1
  RETURNING s.last_value INTO v_seq;

  SELECT a.code INTO STRICT v_code FROM associations a WHERE a.id = p_association_id;
  RETURN format('BND-%s-%s', v_code, lpad(v_seq::text, 10, '0'));
END $$;

CREATE TABLE donation_bonds (
  id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id       uuid        NOT NULL UNIQUE,
  association_id  bigint      NOT NULL REFERENCES associations(id) ON DELETE RESTRICT,
  donor_id        bigint      NOT NULL,
  cause_id        bigint,                                          -- NULL = general donation
  marketer_id     bigint      REFERENCES marketers(id) ON DELETE RESTRICT,
  bond_number     text        NOT NULL,
  channel         text        NOT NULL DEFAULT 'web'
                    CHECK (channel IN ('web','api','pos','mobile','field','bank_transfer')),
  amount_minor    bigint      NOT NULL CHECK (amount_minor > 0),
  currency        char(3)     NOT NULL REFERENCES currencies(code),
  status          text        NOT NULL DEFAULT 'issued'
                    CHECK (status IN ('issued','paid','cancelled','refunded')),
  issued_at       timestamptz NOT NULL DEFAULT now(),
  paid_at         timestamptz,
  cancelled_at    timestamptz,
  refunded_at     timestamptz,
  version         integer     NOT NULL DEFAULT 1,                -- bumped by trigger only
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT bonds_assoc_id_uq     UNIQUE (association_id, id),
  CONSTRAINT bonds_assoc_number_uq UNIQUE (association_id, bond_number),
  CONSTRAINT bonds_donor_fk FOREIGN KEY (association_id, donor_id)
    REFERENCES donors (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT bonds_cause_fk FOREIGN KEY (association_id, cause_id)
    REFERENCES donation_causes (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT bonds_paid_ck      CHECK (status NOT IN ('paid','refunded') OR paid_at IS NOT NULL),
  CONSTRAINT bonds_cancelled_ck CHECK (status <> 'cancelled' OR cancelled_at IS NOT NULL),
  CONSTRAINT bonds_refunded_ck  CHECK (status <> 'refunded' OR refunded_at IS NOT NULL)
);
CREATE INDEX bonds_list_idx     ON donation_bonds (association_id, issued_at DESC, id DESC);
CREATE INDEX bonds_donor_idx    ON donation_bonds (association_id, donor_id, issued_at DESC);
CREATE INDEX bonds_cause_idx    ON donation_bonds (association_id, cause_id, issued_at DESC)
  WHERE cause_id IS NOT NULL;
CREATE INDEX bonds_marketer_idx ON donation_bonds (marketer_id, issued_at DESC)
  WHERE marketer_id IS NOT NULL;
CREATE INDEX bonds_unpaid_idx   ON donation_bonds (issued_at) WHERE status = 'issued';

CREATE OR REPLACE FUNCTION donation_bonds_guard() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    RAISE EXCEPTION 'donation bond % cannot be deleted', OLD.bond_number USING ERRCODE = '23514';
  END IF;

  IF   NEW.public_id      IS DISTINCT FROM OLD.public_id
    OR NEW.association_id IS DISTINCT FROM OLD.association_id
    OR NEW.donor_id       IS DISTINCT FROM OLD.donor_id
    OR NEW.cause_id       IS DISTINCT FROM OLD.cause_id
    OR NEW.marketer_id    IS DISTINCT FROM OLD.marketer_id
    OR NEW.bond_number    IS DISTINCT FROM OLD.bond_number
    OR NEW.channel        IS DISTINCT FROM OLD.channel
    OR NEW.amount_minor   IS DISTINCT FROM OLD.amount_minor
    OR NEW.currency       IS DISTINCT FROM OLD.currency
    OR NEW.issued_at      IS DISTINCT FROM OLD.issued_at
    OR NEW.created_at     IS DISTINCT FROM OLD.created_at THEN
    RAISE EXCEPTION 'donation bond % is immutable after issue', OLD.bond_number USING ERRCODE = '23514';
  END IF;

  IF NEW.status IS DISTINCT FROM OLD.status THEN
    IF NOT (   (OLD.status = 'issued' AND NEW.status IN ('paid','cancelled'))
            OR (OLD.status = 'paid'   AND NEW.status = 'refunded')) THEN
      RAISE EXCEPTION 'invalid bond transition % -> %', OLD.status, NEW.status USING ERRCODE = '23514';
    END IF;
  ELSIF NEW.paid_at      IS DISTINCT FROM OLD.paid_at
     OR NEW.cancelled_at IS DISTINCT FROM OLD.cancelled_at
     OR NEW.refunded_at  IS DISTINCT FROM OLD.refunded_at THEN
    RAISE EXCEPTION 'bond % lifecycle timestamps change only with a status transition', OLD.bond_number
      USING ERRCODE = '23514';
  END IF;

  NEW.version := OLD.version + 1;
  RETURN NEW;
END $$;

CREATE TRIGGER donation_bonds_guard BEFORE UPDATE OR DELETE ON donation_bonds
  FOR EACH ROW EXECUTE FUNCTION donation_bonds_guard();
CREATE TRIGGER donation_bonds_updated_at BEFORE UPDATE ON donation_bonds
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Optional multi-line bonds. When lines exist: sum(lines) = bond amount and bond.cause_id IS NULL.
CREATE TABLE bond_items (
  id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  association_id  bigint      NOT NULL,
  bond_id         bigint      NOT NULL,
  cause_id        bigint      NOT NULL,
  line_no         smallint    NOT NULL CHECK (line_no > 0),
  description     text,
  amount_minor    bigint      NOT NULL CHECK (amount_minor > 0),
  created_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT bond_items_line_uq UNIQUE (association_id, bond_id, line_no),
  CONSTRAINT bond_items_bond_fk FOREIGN KEY (association_id, bond_id)
    REFERENCES donation_bonds (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT bond_items_cause_fk FOREIGN KEY (association_id, cause_id)
    REFERENCES donation_causes (association_id, id) ON DELETE RESTRICT
);
CREATE INDEX bond_items_cause_idx ON bond_items (association_id, cause_id);

CREATE OR REPLACE FUNCTION bond_items_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'bond items are immutable' USING ERRCODE = '23514';
END $$;
CREATE TRIGGER bond_items_immutable BEFORE UPDATE OR DELETE ON bond_items
  FOR EACH ROW EXECUTE FUNCTION bond_items_immutable();

-- Bounded aggregate over ONE bond's lines, checked at COMMIT (allowed by the boundary contract).
CREATE OR REPLACE FUNCTION bond_items_balance_check() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  v_lines  bigint;
  v_amount bigint;
  v_cause  bigint;
BEGIN
  SELECT sum(i.amount_minor) INTO v_lines          -- olapguard:allow bounded (single bond)
    FROM bond_items i
   WHERE i.association_id = NEW.association_id AND i.bond_id = NEW.bond_id;
  SELECT b.amount_minor, b.cause_id INTO v_amount, v_cause
    FROM donation_bonds b
   WHERE b.association_id = NEW.association_id AND b.id = NEW.bond_id;
  IF v_cause IS NOT NULL THEN
    RAISE EXCEPTION 'bond % has a cause_id; multi-line bonds must not', NEW.bond_id USING ERRCODE = '23514';
  END IF;
  IF v_lines <> v_amount THEN
    RAISE EXCEPTION 'bond % lines total % <> bond amount %', NEW.bond_id, v_lines, v_amount
      USING ERRCODE = '23514';
  END IF;
  RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER bond_items_balance AFTER INSERT ON bond_items
  DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW EXECUTE FUNCTION bond_items_balance_check();

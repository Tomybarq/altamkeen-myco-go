-- 0009: payments (charges + refund money movements), monthly partitions, 60-month hot retention
CREATE TABLE payments (
  id                 bigint GENERATED ALWAYS AS IDENTITY,
  public_id          uuid        NOT NULL,                          -- UUIDv7 => created_at derivable
  association_id     bigint      NOT NULL REFERENCES associations(id) ON DELETE RESTRICT,
  bond_id            bigint      NOT NULL,
  kind               text        NOT NULL CHECK (kind IN ('charge','refund')),
  parent_payment_id  bigint,                                        -- refund -> original charge
  parent_created_at  timestamptz,
  method             text        NOT NULL CHECK (method IN
                       ('card','mada','apple_pay','stc_pay','sadad','bank_transfer','cash','wallet')),
  provider           text        NOT NULL,
  provider_ref       text,
  status             text        NOT NULL CHECK (status IN
                       ('initiated','authorized','captured','succeeded','failed','voided')),
  amount_minor       bigint      NOT NULL CHECK (amount_minor > 0),
  currency           char(3)     NOT NULL REFERENCES currencies(code),
  failure_code       text,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, created_at),
  CONSTRAINT payments_bond_fk FOREIGN KEY (association_id, bond_id)
    REFERENCES donation_bonds (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT payments_refund_parent_ck CHECK ((kind = 'refund') = (parent_payment_id IS NOT NULL)),
  CONSTRAINT payments_parent_pair_ck   CHECK ((parent_payment_id IS NULL) = (parent_created_at IS NULL)),
  CONSTRAINT payments_failure_ck       CHECK (status <> 'failed' OR failure_code IS NOT NULL)
) PARTITION BY RANGE (created_at);
-- No FK for parent_payment_id: a FK into a partitioned table blocks DETACH PARTITION.

CREATE INDEX payments_bond_idx     ON payments (association_id, bond_id, created_at DESC);
CREATE INDEX payments_public_idx   ON payments (public_id);
CREATE INDEX payments_provider_idx ON payments (provider, provider_ref) WHERE provider_ref IS NOT NULL;
CREATE INDEX payments_recon_idx    ON payments (created_at) WHERE status IN ('initiated','authorized');
CREATE TRIGGER payments_updated_at BEFORE UPDATE ON payments
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

SELECT partman.create_parent(
  p_parent_table  => 'public.payments',
  p_control       => 'created_at',
  p_interval      => '1 month',
  p_premake       => 3,
  p_default_table => true);
UPDATE partman.part_config
   SET retention            = '60 months',
       retention_keep_table = true,          -- DETACH only; archiver exports Parquet, verifies, then drops
       inherit_privileges   = false          -- app roles reach rows only through the parent (RLS applies)
 WHERE parent_table = 'public.payments';

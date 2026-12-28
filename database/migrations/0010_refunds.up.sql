-- 0010: refund cases (request/approval workflow). The money movement itself is a payments row (kind='refund').
CREATE TABLE refunds (
  id                         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id                  uuid        NOT NULL UNIQUE,
  association_id             bigint      NOT NULL,
  bond_id                    bigint      NOT NULL,
  requested_by_user_id       bigint      NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
  approved_by_user_id        bigint      REFERENCES users(id) ON DELETE RESTRICT,
  reason_code                text        NOT NULL
                               CHECK (reason_code IN ('donor_request','duplicate','fraud','error','other')),
  reason_note                text,
  amount_minor               bigint      NOT NULL CHECK (amount_minor > 0),
  currency                   char(3)     NOT NULL REFERENCES currencies(code),
  status                     text        NOT NULL DEFAULT 'requested'
                               CHECK (status IN ('requested','approved','rejected','processed')),
  refund_payment_id          bigint,
  refund_payment_created_at  timestamptz,
  requested_at               timestamptz NOT NULL DEFAULT now(),
  decided_at                 timestamptz,
  processed_at               timestamptz,
  created_at                 timestamptz NOT NULL DEFAULT now(),
  updated_at                 timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT refunds_assoc_id_uq UNIQUE (association_id, id),
  CONSTRAINT refunds_bond_fk FOREIGN KEY (association_id, bond_id)
    REFERENCES donation_bonds (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT refunds_payment_pair_ck CHECK ((refund_payment_id IS NULL) = (refund_payment_created_at IS NULL)),
  CONSTRAINT refunds_decided_ck CHECK (
    status = 'requested' OR (decided_at IS NOT NULL AND approved_by_user_id IS NOT NULL)),
  CONSTRAINT refunds_processed_ck CHECK (
    status <> 'processed' OR (refund_payment_id IS NOT NULL AND processed_at IS NOT NULL)),
  CONSTRAINT refunds_four_eyes_ck CHECK (approved_by_user_id IS NULL OR approved_by_user_id <> requested_by_user_id)
);
CREATE INDEX refunds_bond_idx  ON refunds (association_id, bond_id);
CREATE INDEX refunds_queue_idx ON refunds (association_id, status, requested_at)
  WHERE status IN ('requested','approved');
CREATE TRIGGER refunds_updated_at BEFORE UPDATE ON refunds
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

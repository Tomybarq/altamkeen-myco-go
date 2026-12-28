-- 0007 — Transactions: append-only payment ledger, monthly RANGE partitions on occurred_at.
CREATE TABLE transactions (
    id              BIGINT GENERATED ALWAYS AS IDENTITY,
    public_id       UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    order_id        BIGINT      NOT NULL REFERENCES orders (id) ON DELETE RESTRICT,
    customer_id     BIGINT      NOT NULL REFERENCES customers (id) ON DELETE RESTRICT,
    kind            TEXT        NOT NULL,
    status          TEXT        NOT NULL,
    amount_minor    BIGINT      NOT NULL,
    currency        CHAR(3)     NOT NULL DEFAULT 'USD',
    provider        TEXT        NOT NULL,
    provider_ref    TEXT,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT transactions_pk PRIMARY KEY (id, occurred_at),
    CONSTRAINT transactions_kind_check CHECK (kind IN ('payment', 'refund', 'chargeback')),
    CONSTRAINT transactions_status_check CHECK (status IN ('pending', 'succeeded', 'failed')),
    CONSTRAINT transactions_amount_check CHECK (amount_minor > 0),
    CONSTRAINT transactions_currency_check CHECK (currency ~ '^[A-Z]{3}$')
) PARTITION BY RANGE (occurred_at);

-- Serves: tenant transaction feed filtered by date range (partition pruning + index).
CREATE INDEX transactions_org_occurred_idx ON transactions (organization_id, occurred_at DESC, id DESC);
-- Serves: all money movements for an order (detail page).
CREATE INDEX transactions_order_idx ON transactions (order_id, occurred_at DESC);
-- Serves: provider reconciliation by external reference.
CREATE INDEX transactions_provider_ref_idx ON transactions (provider, provider_ref)
    WHERE provider_ref IS NOT NULL;
-- Serves: wide range scans (BRIN is ~1% the size of a B-tree).
CREATE INDEX transactions_occurred_brin ON transactions USING brin (occurred_at) WITH (pages_per_range = 32);

-- Historical coverage for seed/backfill + 3 months ahead.
SELECT ensure_monthly_partitions('transactions', 24, 3);

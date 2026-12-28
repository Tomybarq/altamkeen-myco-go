-- 0004 — Customers (tenant-scoped).
CREATE TABLE customers (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id       UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name            TEXT        NOT NULL,
    email           TEXT        NOT NULL,
    country         CHAR(2)     NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'active',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at      TIMESTAMPTZ,
    CONSTRAINT customers_status_check CHECK (status IN ('active', 'blocked')),
    CONSTRAINT customers_country_check CHECK (country ~ '^[A-Z]{2}$'),
    CONSTRAINT customers_email_lower CHECK (email = lower(email))
);

CREATE UNIQUE INDEX customers_public_id_uq ON customers (public_id);
-- Serves: duplicate-customer prevention per tenant (soft-deleted rows excluded).
CREATE UNIQUE INDEX customers_org_email_uq ON customers (organization_id, email)
    WHERE deleted_at IS NULL;
-- Serves: tenant customer list, newest first (keyset pagination).
CREATE INDEX customers_org_created_idx ON customers (organization_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
-- Serves: batch ETL watermark scan.
CREATE INDEX customers_updated_at_idx ON customers (updated_at, id);

CREATE TRIGGER customers_set_updated_at BEFORE UPDATE ON customers
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

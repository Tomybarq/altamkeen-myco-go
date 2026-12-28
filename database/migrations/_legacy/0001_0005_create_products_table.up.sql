-- 0005 — Products (tenant-scoped catalog).
CREATE TABLE products (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id        UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id  BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    sku              TEXT        NOT NULL,
    name             TEXT        NOT NULL,
    category         TEXT        NOT NULL,
    unit_price_minor BIGINT      NOT NULL,
    currency         CHAR(3)     NOT NULL DEFAULT 'USD',
    is_active        BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at       TIMESTAMPTZ,
    CONSTRAINT products_price_check CHECK (unit_price_minor >= 0),
    CONSTRAINT products_currency_check CHECK (currency ~ '^[A-Z]{3}$')
);

CREATE UNIQUE INDEX products_public_id_uq ON products (public_id);
-- Serves: SKU uniqueness per tenant.
CREATE UNIQUE INDEX products_org_sku_uq ON products (organization_id, sku)
    WHERE deleted_at IS NULL;
-- Serves: storefront/catalog listing (active products by category).
CREATE INDEX products_org_category_idx ON products (organization_id, category, id)
    WHERE deleted_at IS NULL AND is_active;
-- Serves: batch ETL watermark scan.
CREATE INDEX products_updated_at_idx ON products (updated_at, id);

CREATE TRIGGER products_set_updated_at BEFORE UPDATE ON products
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

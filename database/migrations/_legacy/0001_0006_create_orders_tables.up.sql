-- 0006 — Orders and order items (transactional core).
CREATE TABLE orders (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id       UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    customer_id     BIGINT      NOT NULL REFERENCES customers (id) ON DELETE RESTRICT,
    number          TEXT        NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending',
    currency        CHAR(3)     NOT NULL DEFAULT 'USD',
    subtotal_minor  BIGINT      NOT NULL,
    discount_minor  BIGINT      NOT NULL DEFAULT 0,
    tax_minor       BIGINT      NOT NULL DEFAULT 0,
    total_minor     BIGINT      NOT NULL,
    placed_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at      TIMESTAMPTZ,
    CONSTRAINT orders_status_check CHECK (status IN ('pending', 'paid', 'fulfilled', 'cancelled', 'refunded')),
    CONSTRAINT orders_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT orders_amounts_nonneg CHECK (subtotal_minor >= 0 AND discount_minor >= 0 AND tax_minor >= 0 AND total_minor >= 0),
    CONSTRAINT orders_discount_bounded CHECK (discount_minor <= subtotal_minor),
    CONSTRAINT orders_total_consistent CHECK (total_minor = subtotal_minor - discount_minor + tax_minor)
);

CREATE UNIQUE INDEX orders_public_id_uq ON orders (public_id);
-- Serves: human-facing order number uniqueness per tenant.
CREATE UNIQUE INDEX orders_org_number_uq ON orders (organization_id, number);
-- Serves: tenant order list, newest first, keyset pagination (WHERE org=? AND placed_at<? ORDER BY placed_at DESC).
CREATE INDEX orders_org_placed_idx ON orders (organization_id, placed_at DESC, id DESC)
    WHERE deleted_at IS NULL;
-- Serves: "orders for one customer" (detail page, support lookups).
CREATE INDEX orders_customer_placed_idx ON orders (customer_id, placed_at DESC);
-- Serves: ops queue of open orders (partial: only rows that still need work).
CREATE INDEX orders_open_idx ON orders (organization_id, placed_at)
    WHERE deleted_at IS NULL AND status IN ('pending', 'paid');
-- Serves: 24-month range scans / partition-like retention without partitioning orders.
CREATE INDEX orders_placed_brin ON orders USING brin (placed_at) WITH (pages_per_range = 64);
-- Serves: batch ETL watermark scan.
CREATE INDEX orders_updated_at_idx ON orders (updated_at, id);

CREATE TRIGGER orders_set_updated_at BEFORE UPDATE ON orders
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE order_items (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id  BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    order_id         BIGINT      NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    product_id       BIGINT      NOT NULL REFERENCES products (id) ON DELETE RESTRICT,
    quantity         INTEGER     NOT NULL,
    unit_price_minor BIGINT      NOT NULL,
    line_total_minor BIGINT      GENERATED ALWAYS AS (quantity * unit_price_minor) STORED,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT order_items_quantity_check CHECK (quantity > 0),
    CONSTRAINT order_items_price_check CHECK (unit_price_minor >= 0)
);

-- Serves: order detail page ("items of this order").
CREATE INDEX order_items_order_idx ON order_items (order_id);
-- Serves: product sales lookup / FK enforcement.
CREATE INDEX order_items_product_idx ON order_items (product_id);

CREATE TRIGGER order_items_set_updated_at BEFORE UPDATE ON order_items
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

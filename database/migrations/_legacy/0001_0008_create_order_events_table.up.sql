-- 0008 — Order events: append-only domain history, monthly partitions on occurred_at.
CREATE TABLE order_events (
    id              BIGINT GENERATED ALWAYS AS IDENTITY,
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    order_id        BIGINT      NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    event_type      TEXT        NOT NULL,
    payload         JSONB       NOT NULL DEFAULT '{}'::jsonb,
    actor_user_id   BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT order_events_pk PRIMARY KEY (id, occurred_at),
    CONSTRAINT order_events_type_check CHECK (event_type IN (
        'order.created', 'order.paid', 'order.fulfilled', 'order.cancelled', 'order.refunded'))
) PARTITION BY RANGE (occurred_at);

-- Serves: order timeline on the detail page (single order, newest first).
CREATE INDEX order_events_order_idx ON order_events (order_id, occurred_at DESC);
-- Serves: tenant event feed / audit for a date range.
CREATE INDEX order_events_org_occurred_idx ON order_events (organization_id, occurred_at DESC, id DESC);
-- Serves: type-filtered scans and ClickHouse sort-key parity.
CREATE INDEX order_events_type_occurred_idx ON order_events (event_type, occurred_at DESC);

SELECT ensure_monthly_partitions('order_events', 24, 3);

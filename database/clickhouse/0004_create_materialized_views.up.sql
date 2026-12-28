-- ClickHouse 0004 — incremental materialized views.
--
-- Design rule: an AggregatingMergeTree MV is only defined over an APPEND-ONLY
-- source, because ReplacingMergeTree rows that change status would be counted
-- again on every update. Mutable facts (donation_bonds, payments, refunds,
-- commission_entries) are aggregated at query time with FINAL instead; their
-- volumes (millions of rows, not billions) keep that well inside the p95 budget.
-- Append-only sources here: domain_events and audit_logs.

-- Operational roll-up of the outbox event stream (event counts per day, aggregate, type).
CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_domain_events_daily
ENGINE = AggregatingMergeTree()
PARTITION BY toYYYYMM(day)
ORDER BY (association_id, day, aggregate_type, event_type)
TTL day + INTERVAL 37 MONTH
AS
SELECT
    association_id,
    toDate(occurred_at) AS day,
    aggregate_type,
    event_type,
    countState() AS event_count
FROM analytics.domain_events
WHERE is_deleted = 0
GROUP BY association_id, day, aggregate_type, event_type;

-- Q10 — audit activity per day, actor scope and action, with distinct actors.
CREATE MATERIALIZED VIEW IF NOT EXISTS analytics.mv_audit_daily
ENGINE = AggregatingMergeTree()
PARTITION BY toYYYYMM(day)
ORDER BY (association_id, day, actor_scope, action)
TTL day + INTERVAL 61 MONTH
AS
SELECT
    association_id,
    toDate(created_at) AS day,
    actor_scope,
    action,
    countState()            AS event_count,
    uniqState(actor_user_id) AS actors
FROM analytics.audit_logs
WHERE is_deleted = 0
GROUP BY association_id, day, actor_scope, action;

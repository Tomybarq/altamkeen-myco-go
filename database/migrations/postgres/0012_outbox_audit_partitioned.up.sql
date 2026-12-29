-- 0012: transactional outbox (daily partitions, 7 days) and audit log (monthly, 24 months hot)
CREATE TABLE outbox_events (
  id              bigint GENERATED ALWAYS AS IDENTITY,
  event_id        uuid        NOT NULL,                 -- deterministic UUIDv5(aggregate:id:event_type) since v1 freeze (Section 3); dedup key downstream
  association_id  bigint      NOT NULL,
  aggregate_type  text        NOT NULL,                 -- 'bond','payment','refund','commission'
  aggregate_id    bigint      NOT NULL,
  event_type      text        NOT NULL,                 -- 'bond.issued','bond.paid','payment.succeeded'
  payload         jsonb       NOT NULL,
  occurred_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);
SELECT partman.create_parent(
  p_parent_table => 'public.outbox_events', p_control => 'occurred_at',
  p_interval => '1 day', p_premake => 7);
UPDATE partman.part_config
   SET retention = '7 days', retention_keep_table = false, inherit_privileges = false
 WHERE parent_table = 'public.outbox_events';

CREATE TABLE audit_logs (
  id                          bigint GENERATED ALWAYS AS IDENTITY,
  association_id              bigint,                    -- NULL = platform-level action
  actor_user_id               bigint,                    -- NULL = system / job
  actor_scope                 text        NOT NULL CHECK (actor_scope IN ('platform','association','system')),
  on_behalf_of_association_id bigint,                    -- operator acting inside an association
  action                      text        NOT NULL,      -- 'bond.cancelled','donor.erased'
  subject_type                text        NOT NULL,
  subject_id                  bigint,
  request_id                  text,
  ip                          inet,
  user_agent                  text,
  changes                     jsonb,
  created_at                  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, created_at),
  CONSTRAINT audit_operator_ck CHECK (on_behalf_of_association_id IS NULL OR actor_scope = 'platform')
) PARTITION BY RANGE (created_at);
CREATE INDEX audit_subject_idx  ON audit_logs (association_id, subject_type, subject_id, created_at DESC);
CREATE INDEX audit_actor_idx    ON audit_logs (association_id, actor_user_id, created_at DESC)
  WHERE actor_user_id IS NOT NULL;
CREATE INDEX audit_operator_idx ON audit_logs (on_behalf_of_association_id, created_at DESC)
  WHERE on_behalf_of_association_id IS NOT NULL;
SELECT partman.create_parent(
  p_parent_table => 'public.audit_logs', p_control => 'created_at',
  p_interval => '1 month', p_premake => 3);
UPDATE partman.part_config
   SET retention = '24 months', retention_keep_table = true, inherit_privileges = false
 WHERE parent_table = 'public.audit_logs';

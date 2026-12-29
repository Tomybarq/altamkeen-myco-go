-- 0014: idempotency keys and failed jobs
CREATE TABLE idempotency_keys (
  association_id   bigint      NOT NULL REFERENCES associations(id) ON DELETE CASCADE,
  scope            text        NOT NULL,          -- 'api:bonds.store', 'webhook:moyasar'
  key              text        NOT NULL CHECK (length(key) BETWEEN 8 AND 255),
  request_hash     bytea       NOT NULL,
  response_status  smallint,
  response_body    jsonb,
  locked_at        timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (association_id, scope, key)
);
CREATE INDEX idempotency_purge_idx ON idempotency_keys (created_at);   -- 48h purge job

CREATE TABLE failed_jobs (
  id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  uuid       uuid        NOT NULL UNIQUE,
  queue      text        NOT NULL,
  payload    jsonb       NOT NULL,
  exception  text        NOT NULL,
  failed_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX failed_jobs_recent_idx ON failed_jobs (failed_at DESC);

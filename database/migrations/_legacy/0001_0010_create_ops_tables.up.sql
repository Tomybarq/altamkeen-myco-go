-- 0010 — Operational tables: failed queue jobs and batch-ETL watermarks.
CREATE TABLE failed_jobs (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    uuid       UUID        NOT NULL DEFAULT gen_random_uuid(),
    connection TEXT        NOT NULL DEFAULT 'redis',
    queue      TEXT        NOT NULL DEFAULT 'default',
    payload    JSONB       NOT NULL,
    exception  TEXT        NOT NULL,
    failed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT failed_jobs_uuid_uq UNIQUE (uuid)
);

-- Serves: queue:failed listing, newest first.
CREATE INDEX failed_jobs_failed_at_idx ON failed_jobs (failed_at DESC);

CREATE TABLE etl_watermarks (
    pipeline   TEXT        PRIMARY KEY,
    last_value TIMESTAMPTZ NOT NULL,
    last_id    BIGINT      NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

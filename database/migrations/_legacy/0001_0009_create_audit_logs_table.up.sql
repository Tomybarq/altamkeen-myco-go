-- 0009 — Audit logs: security/ops trail, monthly partitions on created_at.
-- Never replicated to the analytical store (PII + security boundary).
CREATE TABLE audit_logs (
    id              BIGINT GENERATED ALWAYS AS IDENTITY,
    organization_id BIGINT      REFERENCES organizations (id) ON DELETE SET NULL,
    user_id         BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    action          TEXT        NOT NULL,
    subject_type    TEXT,
    subject_id      BIGINT,
    ip              INET,
    user_agent      TEXT,
    metadata        JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT audit_logs_pk PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

-- Serves: tenant audit trail for a period.
CREATE INDEX audit_logs_org_created_idx ON audit_logs (organization_id, created_at DESC, id DESC);
-- Serves: "what did this user do" investigations.
CREATE INDEX audit_logs_user_created_idx ON audit_logs (user_id, created_at DESC);
-- Serves: lookup of actions on a specific subject (e.g. one order).
CREATE INDEX audit_logs_subject_idx ON audit_logs (subject_type, subject_id, created_at DESC);

SELECT ensure_monthly_partitions('audit_logs', 24, 3);

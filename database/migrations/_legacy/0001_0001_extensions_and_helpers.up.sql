-- 0001 — Extensions, shared trigger function, partition helper.
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END $$;

-- Creates monthly RANGE partitions on (p_col) for [now - p_months_back, now + p_months_ahead].
-- Called by migrations for historical coverage and daily by the scheduler (0, 3).
CREATE OR REPLACE FUNCTION ensure_monthly_partitions(
    p_parent regclass, p_months_back int DEFAULT 0, p_months_ahead int DEFAULT 2
) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    v_base  date := date_trunc('month', now() AT TIME ZONE 'UTC')::date;
    v_i     int;
    v_start date;
    v_end   date;
    v_name  text;
BEGIN
    FOR v_i IN (-p_months_back)..p_months_ahead LOOP
        v_start := (v_base + make_interval(months => v_i))::date;
        v_end   := (v_start + interval '1 month')::date;
        v_name  := format('%s_p%s', p_parent::text, to_char(v_start, 'YYYYMM'));
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%L) TO (%L)',
            v_name, p_parent, v_start, v_end);
    END LOOP;
END $$;

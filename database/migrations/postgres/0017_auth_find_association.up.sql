-- 0017_auth_find_association
-- ADR: docs/adr/0006-web-login-and-tenant-from-session.md
-- The login form names an association by its public code (the AS001 in
-- BND-AS001-...). Login runs before any association context exists, and
-- associations is fail-closed under RLS for app_rw, so the code is resolved
-- through this SECURITY DEFINER function (owned by app_migrator, the table
-- owner), exactly like auth_find_user() in 0004. Only associations that may
-- sign in (onboarding or active, not deleted) are returned; NULL otherwise.
CREATE OR REPLACE FUNCTION auth_find_association(p_code text)
RETURNS bigint
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT a.id
    FROM associations a
   WHERE a.code = upper(btrim(p_code))
     AND a.deleted_at IS NULL
     AND a.status IN ('onboarding', 'active')
$$;
REVOKE ALL ON FUNCTION auth_find_association(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION auth_find_association(text) TO app_rw, app_platform;

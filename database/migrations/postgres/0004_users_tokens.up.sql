-- 0004: users (platform operator staff + association staff) and API tokens
CREATE TABLE users (
  id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id          uuid        NOT NULL UNIQUE,
  scope              text        NOT NULL CHECK (scope IN ('platform','association')),
  association_id     bigint      REFERENCES associations(id) ON DELETE RESTRICT,
  email              citext      NOT NULL,
  name               text        NOT NULL,
  password_hash      text        NOT NULL,                       -- argon2id encoded
  role               text        NOT NULL,
  locale             text        NOT NULL DEFAULT 'ar' CHECK (locale IN ('ar','en')),
  mfa_enabled        boolean     NOT NULL DEFAULT false,
  email_verified_at  timestamptz,
  last_login_at      timestamptz,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  deleted_at         timestamptz,
  CONSTRAINT users_assoc_id_uq UNIQUE (association_id, id),
  CONSTRAINT users_scope_ck CHECK ((scope = 'platform') = (association_id IS NULL)),
  CONSTRAINT users_role_ck CHECK (
       (scope = 'platform'    AND role IN ('super_admin','platform_admin','platform_staff'))
    OR (scope = 'association' AND role IN ('assoc_owner','assoc_admin','assoc_staff','assoc_viewer')))
);
CREATE UNIQUE INDEX users_platform_email_uq ON users (email)
  WHERE scope = 'platform' AND deleted_at IS NULL;
CREATE UNIQUE INDEX users_assoc_email_uq ON users (association_id, email)
  WHERE scope = 'association' AND deleted_at IS NULL;
CREATE TRIGGER users_updated_at BEFORE UPDATE ON users
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Login runs before an association context exists, so it goes through this
-- SECURITY DEFINER function (owned by app_migrator, the table owner => not subject to RLS).
CREATE OR REPLACE FUNCTION auth_find_user(p_association_id bigint, p_email citext)
RETURNS TABLE (user_id bigint, user_public_id uuid, user_scope text,
               user_association_id bigint, user_password_hash text, user_role text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT u.id, u.public_id, u.scope, u.association_id, u.password_hash, u.role
    FROM users u
   WHERE u.email = p_email
     AND u.deleted_at IS NULL
     AND (   (p_association_id IS NULL AND u.scope = 'platform')
          OR (u.scope = 'association' AND u.association_id = p_association_id))
$$;
REVOKE ALL ON FUNCTION auth_find_user(bigint, citext) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION auth_find_user(bigint, citext) TO app_rw, app_platform;

CREATE TABLE personal_access_tokens (
  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  user_id       bigint      NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name          text        NOT NULL,
  token_hash    bytea       NOT NULL UNIQUE CHECK (length(token_hash) = 32),   -- sha256
  abilities     text[]      NOT NULL DEFAULT '{*}',
  last_used_at  timestamptz,
  expires_at    timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pat_user_idx   ON personal_access_tokens (user_id);
CREATE INDEX pat_expiry_idx ON personal_access_tokens (expires_at) WHERE expires_at IS NOT NULL;
CREATE TRIGGER pat_updated_at BEFORE UPDATE ON personal_access_tokens
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

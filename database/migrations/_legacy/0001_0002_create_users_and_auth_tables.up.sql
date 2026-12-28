-- 0002 — Users and Sanctum-style personal access tokens.
CREATE TABLE users (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id         UUID        NOT NULL DEFAULT gen_random_uuid(),
    name              TEXT        NOT NULL,
    email             TEXT        NOT NULL,
    password_hash     TEXT        NOT NULL,
    role              TEXT        NOT NULL DEFAULT 'member',
    locale            TEXT        NOT NULL DEFAULT 'en',
    email_verified_at TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at        TIMESTAMPTZ,
    CONSTRAINT users_role_check   CHECK (role IN ('admin', 'manager', 'member')),
    CONSTRAINT users_locale_check CHECK (locale IN ('en', 'ar')),
    CONSTRAINT users_email_lower  CHECK (email = lower(email))
);

CREATE UNIQUE INDEX users_public_id_uq ON users (public_id);
-- Serves: login lookup by email; unique enforcement case-insensitively.
CREATE UNIQUE INDEX users_email_uq ON users (email) WHERE deleted_at IS NULL;

CREATE TRIGGER users_set_updated_at BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE personal_access_tokens (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT        NOT NULL,
    token_hash   CHAR(64)    NOT NULL,
    abilities    TEXT[]      NOT NULL DEFAULT '{}',
    last_used_at TIMESTAMPTZ,
    expires_at   TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT personal_access_tokens_hash_uq UNIQUE (token_hash)
);

-- Serves: revoke-all-tokens-for-user and token listing.
CREATE INDEX personal_access_tokens_user_idx ON personal_access_tokens (user_id);

-- Serves: periodic prune of expired tokens (scheduler).
CREATE INDEX personal_access_tokens_expires_idx ON personal_access_tokens (expires_at)
    WHERE expires_at IS NOT NULL;

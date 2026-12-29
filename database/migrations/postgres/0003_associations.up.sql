-- 0003: associations = tenants (each partner charity is one tenant)
CREATE TABLE associations (
  id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id         uuid        NOT NULL UNIQUE,                 -- UUIDv7 from the app
  code              text        NOT NULL CHECK (code ~ '^[A-Z0-9]{2,10}$'),  -- used in BND-{code}-{seq}
  slug              citext      NOT NULL,
  name_ar           text        NOT NULL CHECK (length(name_ar) BETWEEN 1 AND 200),
  name_en           text,
  license_number    text,                                        -- NCNP licence
  default_currency  char(3)     NOT NULL DEFAULT 'SAR' REFERENCES currencies(code),
  locale            text        NOT NULL DEFAULT 'ar' CHECK (locale IN ('ar','en')),
  timezone          text        NOT NULL DEFAULT 'Asia/Riyadh',
  status            text        NOT NULL DEFAULT 'onboarding'
                      CHECK (status IN ('onboarding','active','suspended','offboarded')),
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  deleted_at        timestamptz
);
CREATE UNIQUE INDEX associations_code_uq    ON associations (code) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX associations_slug_uq    ON associations (slug) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX associations_license_uq ON associations (license_number)
  WHERE deleted_at IS NULL AND license_number IS NOT NULL;
CREATE TRIGGER associations_updated_at BEFORE UPDATE ON associations
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

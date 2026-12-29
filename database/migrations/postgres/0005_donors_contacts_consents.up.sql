-- 0005: donors, donor contacts (PDPL consent), data-processing consents
CREATE TABLE donors (
  id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id            uuid        NOT NULL UNIQUE,
  association_id       bigint      NOT NULL REFERENCES associations(id) ON DELETE RESTRICT,
  donor_type           text        NOT NULL DEFAULT 'individual'
                         CHECK (donor_type IN ('individual','organization')),
  display_name         text,                                   -- NULL after PDPL erasure
  organization_cr      text,                                   -- commercial registration (organizations)
  country              char(2) CHECK (country ~ '^[A-Z]{2}$'),
  city                 text,
  is_anonymous         boolean     NOT NULL DEFAULT false,
  kyc_level            text        NOT NULL DEFAULT 'none' CHECK (kyc_level IN ('none','basic','enhanced')),
  kyc_verified_at      timestamptz,
  acquisition_channel  text        NOT NULL DEFAULT 'direct',
  erased_at            timestamptz,                            -- PDPL pseudonymisation
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  deleted_at           timestamptz,
  CONSTRAINT donors_assoc_id_uq UNIQUE (association_id, id),
  CONSTRAINT donors_kyc_ck  CHECK (kyc_level = 'none' OR kyc_verified_at IS NOT NULL),
  CONSTRAINT donors_name_ck CHECK (erased_at IS NOT NULL OR is_anonymous OR display_name IS NOT NULL),
  CONSTRAINT donors_org_ck  CHECK (donor_type = 'organization' OR organization_cr IS NULL)
);
CREATE INDEX donors_list_idx ON donors (association_id, created_at DESC, id DESC)
  WHERE deleted_at IS NULL;
CREATE INDEX donors_name_trgm_idx ON donors USING gin (display_name gin_trgm_ops)
  WHERE deleted_at IS NULL AND erased_at IS NULL;
CREATE TRIGGER donors_updated_at BEFORE UPDATE ON donors
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE donor_contacts (
  id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  public_id            uuid        NOT NULL UNIQUE,
  association_id       bigint      NOT NULL,
  donor_id             bigint      NOT NULL,
  contact_type         text        NOT NULL CHECK (contact_type IN ('phone','email','address','other')),
  value                text        NOT NULL,                   -- as entered
  value_normalized     text        NOT NULL,                   -- lower(email) / E.164 / trimmed
  is_primary           boolean     NOT NULL DEFAULT false,
  consent_marketing    boolean     NOT NULL DEFAULT false,
  consent_verified_at  timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  deleted_at           timestamptz,
  CONSTRAINT donor_contacts_donor_fk FOREIGN KEY (association_id, donor_id)
    REFERENCES donors (association_id, id) ON DELETE CASCADE,
  CONSTRAINT donor_contacts_phone_ck CHECK (
    contact_type <> 'phone' OR value_normalized ~ '^\+[1-9][0-9]{6,14}$'),
  CONSTRAINT donor_contacts_email_ck CHECK (
    contact_type <> 'email'
    OR (value_normalized ~ '^[^@\s]+@[^@\s]+\.[^@\s]+$' AND value_normalized = lower(value_normalized))),
  CONSTRAINT donor_contacts_consent_ck CHECK (NOT consent_marketing OR consent_verified_at IS NOT NULL)
);
CREATE UNIQUE INDEX donor_contacts_value_uq ON donor_contacts (association_id, contact_type, value_normalized)
  WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX donor_contacts_primary_uq ON donor_contacts (donor_id, contact_type)
  WHERE is_primary AND deleted_at IS NULL;
CREATE INDEX donor_contacts_donor_idx ON donor_contacts (association_id, donor_id)
  WHERE deleted_at IS NULL;
CREATE TRIGGER donor_contacts_updated_at BEFORE UPDATE ON donor_contacts
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Append-only consent history. Only revoked_at may change (column grant in 0015).
CREATE TABLE data_processing_consents (
  id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  association_id       bigint      NOT NULL,
  donor_id             bigint      NOT NULL,
  purpose              text        NOT NULL
                         CHECK (purpose IN ('marketing','donation_receipt','anonymous_stats')),
  granted              boolean     NOT NULL,
  granted_at           timestamptz,
  revoked_at           timestamptz,
  source               text        NOT NULL CHECK (source IN ('web','paper','call','import')),
  evidence_ref         text,
  recorded_by_user_id  bigint      REFERENCES users(id) ON DELETE RESTRICT,
  created_at           timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT consents_donor_fk FOREIGN KEY (association_id, donor_id)
    REFERENCES donors (association_id, id) ON DELETE RESTRICT,
  CONSTRAINT consents_granted_ck CHECK (NOT granted OR granted_at IS NOT NULL),
  CONSTRAINT consents_revoke_ck  CHECK (revoked_at IS NULL OR (granted AND revoked_at >= granted_at))
);
CREATE UNIQUE INDEX consents_active_uq ON data_processing_consents (donor_id, purpose)
  WHERE granted AND revoked_at IS NULL;
CREATE INDEX consents_donor_idx ON data_processing_consents (association_id, donor_id, purpose, created_at DESC);

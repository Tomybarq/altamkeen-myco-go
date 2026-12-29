-- In-memory lookups for labels and FX. Source queries use FINAL because sources are ReplacingMergeTree.
-- Credentials: a read-only 'dict_reader' user scoped to altamkeen (created in Section 7 users.xml).

CREATE DICTIONARY altamkeen.dict_association
(
    association_id    UInt64,
    code              String,
    name_ar           String,
    default_currency  String
)
PRIMARY KEY association_id
SOURCE(CLICKHOUSE(USER 'dict_reader' QUERY
  'SELECT association_id, code, name_ar, default_currency FROM altamkeen.dim_association FINAL WHERE _is_deleted = 0'))
LAYOUT(HASHED())
LIFETIME(MIN 60 MAX 120);

CREATE DICTIONARY altamkeen.dict_cause
(
    association_id       UInt64,
    cause_id             UInt64,
    title_ar             String,
    title_en             String,
    category             String,
    target_amount_minor  Int64,
    currency             String
)
PRIMARY KEY association_id, cause_id
SOURCE(CLICKHOUSE(USER 'dict_reader' QUERY
  'SELECT association_id, cause_id, title_ar, title_en, category, target_amount_minor, currency FROM altamkeen.dim_cause FINAL WHERE _is_deleted = 0'))
LAYOUT(COMPLEX_KEY_HASHED())
LIFETIME(MIN 60 MAX 120);

CREATE DICTIONARY altamkeen.dict_fx
(
    currency    String,
    valid_from  Date,
    valid_to    Date,
    sar_factor  Decimal(18, 9)
)
PRIMARY KEY currency
SOURCE(CLICKHOUSE(USER 'dict_reader' QUERY
  'SELECT currency, valid_from, valid_to, sar_factor FROM altamkeen.fx_rates FINAL'))
LAYOUT(COMPLEX_KEY_RANGE_HASHED())
RANGE(MIN valid_from MAX valid_to)
LIFETIME(MIN 300 MAX 600);

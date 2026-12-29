# Section 1 — OLTP Data Model (PostgreSQL 16)

> **Normative DDL:** `database/migrations/postgres/*.up.sql` (frozen v1, see DB-DESIGN-v1-FROZEN.md). This section is the reviewed design; the SQL files are byte-for-byte the same schema.
> **Scope:** transactional writes only. No analytical aggregation lives here (see Design Doc §4).

## 1.1 Conventions

| Concern | Rule |
|---|---|
| Primary key | `BIGINT GENERATED ALWAYS AS IDENTITY` (compact, sequential; required for partitioned tables to include partition key) |
| External identifier | `public_id UUID NOT NULL DEFAULT gen_random_uuid()` + unique index; URLs/APIs expose `public_id` only |
| Money | `BIGINT` minor units + `CHAR(3)` currency; `CHECK` constraints enforce non-negativity and arithmetic consistency |
| Time | `TIMESTAMPTZ NOT NULL DEFAULT now()`; `updated_at` maintained by the `set_updated_at()` trigger |
| Soft delete | `deleted_at TIMESTAMPTZ NULL`; partial unique indexes and partial list indexes exclude deleted rows |
| Tenancy | `organization_id` on every business row; composite indexes lead with `organization_id` |
| Text enums | `TEXT` + named `CHECK` constraint (cheap to extend with `ALTER ... DROP/ADD CONSTRAINT ... NOT VALID`) |
| Emails | stored lowercase; `CHECK (email = lower(email))`; uniqueness via partial unique index |

## 1.2 ERD

```mermaid
erDiagram
    USERS ||--o{ MEMBERSHIPS : "has"
    ORGANIZATIONS ||--o{ MEMBERSHIPS : "has"
    USERS ||--o{ PERSONAL_ACCESS_TOKENS : "owns"
    ORGANIZATIONS ||--o{ CUSTOMERS : "owns"
    ORGANIZATIONS ||--o{ PRODUCTS : "owns"
    ORGANIZATIONS ||--o{ ORDERS : "owns"
    CUSTOMERS ||--o{ ORDERS : "places"
    ORDERS ||--|{ ORDER_ITEMS : "contains"
    PRODUCTS ||--o{ ORDER_ITEMS : "referenced by"
    ORDERS ||--o{ TRANSACTIONS : "settled by"
    CUSTOMERS ||--o{ TRANSACTIONS : "payer"
    ORDERS ||--o{ ORDER_EVENTS : "emits"
    USERS ||--o{ ORDER_EVENTS : "acts (nullable)"
    ORGANIZATIONS ||--o{ AUDIT_LOGS : "records (nullable)"
    USERS ||--o{ AUDIT_LOGS : "records (nullable)"

    USERS {
        bigint id PK
        uuid public_id UK
        text name
        text email UK "lowercase, partial"
        text password_hash
        text role "admin|manager|member"
        text locale "en|ar"
        timestamptz email_verified_at "nullable"
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at "nullable (soft delete)"
    }
    ORGANIZATIONS {
        bigint id PK
        uuid public_id UK
        text name
        text slug UK
        text plan "free|pro|enterprise"
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at "nullable"
    }
    MEMBERSHIPS {
        bigint id PK
        bigint organization_id FK
        bigint user_id FK
        text role "owner|admin|member"
        timestamptz created_at
        timestamptz updated_at
    }
    CUSTOMERS {
        bigint id PK
        uuid public_id UK
        bigint organization_id FK
        text name
        text email "UK per org (partial)"
        char country "ISO-3166 alpha-2"
        text status "active|blocked"
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at "nullable"
    }
    PRODUCTS {
        bigint id PK
        uuid public_id UK
        bigint organization_id FK
        text sku "UK per org (partial)"
        text name
        text category
        bigint unit_price_minor
        char currency
        boolean is_active
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at "nullable"
    }
    ORDERS {
        bigint id PK
        uuid public_id UK
        bigint organization_id FK
        bigint customer_id FK
        text number "UK per org"
        text status "pending|paid|fulfilled|cancelled|refunded"
        char currency
        bigint subtotal_minor
        bigint discount_minor
        bigint tax_minor
        bigint total_minor "CHECK = subtotal-discount+tax"
        timestamptz placed_at
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at "nullable"
    }
    ORDER_ITEMS {
        bigint id PK
        bigint order_id FK "ON DELETE CASCADE"
        bigint product_id FK "ON DELETE RESTRICT"
        int quantity "> 0"
        bigint unit_price_minor
        bigint line_total_minor "GENERATED STORED"
        timestamptz created_at
        timestamptz updated_at
    }
    TRANSACTIONS {
        bigint id PK "composite (id, occurred_at)"
        uuid public_id
        bigint organization_id FK
        bigint order_id FK
        bigint customer_id FK
        text kind "payment|refund|chargeback"
        text status "pending|succeeded|failed"
        bigint amount_minor "> 0"
        char currency
        text provider
        text provider_ref "nullable"
        timestamptz occurred_at "PARTITION KEY (monthly)"
        timestamptz created_at
    }
    ORDER_EVENTS {
        bigint id PK "composite (id, occurred_at)"
        bigint organization_id FK
        bigint order_id FK
        text event_type "order.created|paid|fulfilled|cancelled|refunded"
        jsonb payload
        bigint actor_user_id FK "nullable"
        timestamptz occurred_at "PARTITION KEY (monthly)"
    }
    AUDIT_LOGS {
        bigint id PK "composite (id, created_at)"
        bigint organization_id FK "nullable"
        bigint user_id FK "nullable"
        text action
        text subject_type "nullable"
        bigint subject_id "nullable"
        inet ip "nullable"
        text user_agent "nullable"
        jsonb metadata
        timestamptz created_at "PARTITION KEY (monthly)"
    }
```

Cardinality notes: `orders` → `order_items` is **1 : 1..n** (an order always has ≥ 1 line; enforced in `OrderService`, not by a constraint). `transactions` → `orders` is **n : 1**, `order_events` → `orders` is **n : 1**; both are append-only. `customers`, `products`, `orders` use soft delete; `order_items`, `transactions`, `order_events`, `audit_logs` are physically deleted or cascade-deleted only through their parent.

## 1.3 Table-by-table DDL

### 0001 — Extensions & helpers

```sql
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE FUNCTION set_updated_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN NEW.updated_at = now(); RETURN NEW; END $$;

CREATE FUNCTION ensure_monthly_partitions(p_parent regclass, p_months_back int DEFAULT 0, p_months_ahead int DEFAULT 2)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE v_base date := date_trunc('month', now() AT TIME ZONE 'UTC')::date;
        v_i int; v_start date; v_end date; v_name text;
BEGIN
  FOR v_i IN (-p_months_back)..p_months_ahead LOOP
    v_start := (v_base + make_interval(months => v_i))::date;
    v_end   := (v_start + interval '1 month')::date;
    v_name  := format('%s_p%s', p_parent::text, to_char(v_start, 'YYYYMM'));
    EXECUTE format('CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%L) TO (%L)', v_name, p_parent, v_start, v_end);
  END LOOP;
END $$;
```

### 0002 — `users`, `personal_access_tokens`

```sql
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
CREATE UNIQUE INDEX users_email_uq ON users (email) WHERE deleted_at IS NULL;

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
```

`ON DELETE CASCADE` on `user_id`: deleting a user revokes all tokens. Tokens are stored **SHA-256 hashed** (plaintext shown once, Laravel Sanctum style).

### 0003 — `organizations`, `memberships`

```sql
CREATE TABLE organizations (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id  UUID        NOT NULL DEFAULT gen_random_uuid(),
    name       TEXT        NOT NULL,
    slug       TEXT        NOT NULL,
    plan       TEXT        NOT NULL DEFAULT 'free',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    CONSTRAINT organizations_plan_check CHECK (plan IN ('free', 'pro', 'enterprise')),
    CONSTRAINT organizations_slug_format CHECK (slug ~ '^[a-z0-9]([a-z0-9-]{1,48}[a-z0-9])$')
);
CREATE UNIQUE INDEX organizations_public_id_uq ON organizations (public_id);
CREATE UNIQUE INDEX organizations_slug_uq ON organizations (slug) WHERE deleted_at IS NULL;

CREATE TABLE memberships (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    user_id         BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role            TEXT        NOT NULL DEFAULT 'member',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT memberships_role_check CHECK (role IN ('owner', 'admin', 'member')),
    CONSTRAINT memberships_org_user_uq UNIQUE (organization_id, user_id)
);
```

### 0004 — `customers`

```sql
CREATE TABLE customers (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id       UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name            TEXT        NOT NULL,
    email           TEXT        NOT NULL,
    country         CHAR(2)     NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'active',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at      TIMESTAMPTZ,
    CONSTRAINT customers_status_check CHECK (status IN ('active', 'blocked')),
    CONSTRAINT customers_country_check CHECK (country ~ '^[A-Z]{2}$'),
    CONSTRAINT customers_email_lower CHECK (email = lower(email))
);
CREATE UNIQUE INDEX customers_public_id_uq ON customers (public_id);
CREATE UNIQUE INDEX customers_org_email_uq ON customers (organization_id, email) WHERE deleted_at IS NULL;
```

### 0005 — `products`

```sql
CREATE TABLE products (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id        UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id  BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    sku              TEXT        NOT NULL,
    name             TEXT        NOT NULL,
    category         TEXT        NOT NULL,
    unit_price_minor BIGINT      NOT NULL,
    currency         CHAR(3)     NOT NULL DEFAULT 'USD',
    is_active        BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at       TIMESTAMPTZ,
    CONSTRAINT products_price_check CHECK (unit_price_minor >= 0),
    CONSTRAINT products_currency_check CHECK (currency ~ '^[A-Z]{3}$')
);
CREATE UNIQUE INDEX products_public_id_uq ON products (public_id);
CREATE UNIQUE INDEX products_org_sku_uq ON products (organization_id, sku) WHERE deleted_at IS NULL;
```

### 0006 — `orders`, `order_items`

```sql
CREATE TABLE orders (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    public_id       UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    customer_id     BIGINT      NOT NULL REFERENCES customers (id) ON DELETE RESTRICT,
    number          TEXT        NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending',
    currency        CHAR(3)     NOT NULL DEFAULT 'USD',
    subtotal_minor  BIGINT      NOT NULL,
    discount_minor  BIGINT      NOT NULL DEFAULT 0,
    tax_minor       BIGINT      NOT NULL DEFAULT 0,
    total_minor     BIGINT      NOT NULL,
    placed_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at      TIMESTAMPTZ,
    CONSTRAINT orders_status_check CHECK (status IN ('pending', 'paid', 'fulfilled', 'cancelled', 'refunded')),
    CONSTRAINT orders_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT orders_amounts_nonneg CHECK (subtotal_minor >= 0 AND discount_minor >= 0 AND tax_minor >= 0 AND total_minor >= 0),
    CONSTRAINT orders_discount_bounded CHECK (discount_minor <= subtotal_minor),
    CONSTRAINT orders_total_consistent CHECK (total_minor = subtotal_minor - discount_minor + tax_minor)
);
CREATE UNIQUE INDEX orders_public_id_uq ON orders (public_id);
CREATE UNIQUE INDEX orders_org_number_uq ON orders (organization_id, number);

CREATE TABLE order_items (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id         BIGINT      NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    product_id       BIGINT      NOT NULL REFERENCES products (id) ON DELETE RESTRICT,
    quantity         INTEGER     NOT NULL,
    unit_price_minor BIGINT      NOT NULL,
    line_total_minor BIGINT      GENERATED ALWAYS AS (quantity * unit_price_minor) STORED,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT order_items_quantity_check CHECK (quantity > 0),
    CONSTRAINT order_items_price_check CHECK (unit_price_minor >= 0)
);
```

`ON DELETE RESTRICT` on `customer_id`/`product_id` protects financial history; tenants are expected to soft-delete. `order_items` cascades with its order (an order hard-deleted is an ops-only action).

### 0007 — `transactions` (partitioned)

```sql
CREATE TABLE transactions (
    id              BIGINT GENERATED ALWAYS AS IDENTITY,
    public_id       UUID        NOT NULL DEFAULT gen_random_uuid(),
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    order_id        BIGINT      NOT NULL REFERENCES orders (id) ON DELETE RESTRICT,
    customer_id     BIGINT      NOT NULL REFERENCES customers (id) ON DELETE RESTRICT,
    kind            TEXT        NOT NULL,
    status          TEXT        NOT NULL,
    amount_minor    BIGINT      NOT NULL,
    currency        CHAR(3)     NOT NULL DEFAULT 'USD',
    provider        TEXT        NOT NULL,
    provider_ref    TEXT,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT transactions_pk PRIMARY KEY (id, occurred_at),
    CONSTRAINT transactions_kind_check CHECK (kind IN ('payment', 'refund', 'chargeback')),
    CONSTRAINT transactions_status_check CHECK (status IN ('pending', 'succeeded', 'failed')),
    CONSTRAINT transactions_amount_check CHECK (amount_minor > 0),
    CONSTRAINT transactions_currency_check CHECK (currency ~ '^[A-Z]{3}$')
) PARTITION BY RANGE (occurred_at);
```

`amount_minor` is always positive; direction is encoded by `kind`. Ledger rows are immutable (no `updated_at`; corrections are new rows).

### 0008 — `order_events` (partitioned)

```sql
CREATE TABLE order_events (
    id              BIGINT GENERATED ALWAYS AS IDENTITY,
    organization_id BIGINT      NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    order_id        BIGINT      NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    event_type      TEXT        NOT NULL,
    payload         JSONB       NOT NULL DEFAULT '{}'::jsonb,
    actor_user_id   BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT order_events_pk PRIMARY KEY (id, occurred_at),
    CONSTRAINT order_events_type_check CHECK (event_type IN (
        'order.created', 'order.paid', 'order.fulfilled', 'order.cancelled', 'order.refunded'))
) PARTITION BY RANGE (occurred_at);
```

### 0009 — `audit_logs` (partitioned)

```sql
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
```

### 0010 — `failed_jobs`, `etl_watermarks`

```sql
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
CREATE INDEX failed_jobs_failed_at_idx ON failed_jobs (failed_at DESC);

CREATE TABLE etl_watermarks (
    pipeline   TEXT        PRIMARY KEY,
    last_value TIMESTAMPTZ NOT NULL,
    last_id    BIGINT      NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

## 1.4 Indexing strategy (index → query it serves)

| Table | Index | Type | Query served |
|---|---|---|---|
| users | `users_email_uq (email) WHERE deleted_at IS NULL` | partial unique | login lookup; duplicate prevention |
| users | `users_public_id_uq (public_id)` | unique | API route model binding `/users/{public_id}` |
| personal_access_tokens | `personal_access_tokens_user_idx (user_id)` | btree | revoke-all-for-user; token list |
| personal_access_tokens | `personal_access_tokens_expires_idx (expires_at) WHERE expires_at IS NOT NULL` | partial | scheduler prune of expired tokens |
| memberships | `memberships_user_idx (user_id)` | btree | "orgs for current user" on each request |
| memberships | `memberships_org_user_uq (organization_id, user_id)` | unique | membership check + duplicate prevention |
| customers | `customers_org_email_uq (organization_id, email) WHERE deleted_at IS NULL` | partial unique | duplicate prevention |
| customers | `customers_org_created_idx (organization_id, created_at DESC, id DESC) WHERE deleted_at IS NULL` | partial covering-ish | customer list with keyset pagination |
| customers/products/orders | `*_updated_at_idx (updated_at, id)` | btree | batch ETL watermark scan (Section 3) |
| products | `products_org_sku_uq (organization_id, sku) WHERE deleted_at IS NULL` | partial unique | SKU uniqueness |
| products | `products_org_category_idx (organization_id, category, id) WHERE deleted_at IS NULL AND is_active` | partial | active catalog by category |
| orders | `orders_org_number_uq (organization_id, number)` | unique | idempotent order creation by number |
| orders | `orders_org_placed_idx (organization_id, placed_at DESC, id DESC) WHERE deleted_at IS NULL` | partial | order list page, keyset pagination, status filter (in-index order) |
| orders | `orders_customer_placed_idx (customer_id, placed_at DESC)` | btree | orders of one customer |
| orders | `orders_open_idx (organization_id, placed_at) WHERE deleted_at IS NULL AND status IN ('pending','paid')` | partial | ops work queue |
| orders | `orders_placed_brin (placed_at)` BRIN, `pages_per_range=64` | BRIN | range scans during reconciliation/backfill |
| order_items | `order_items_order_idx (order_id)` | btree | detail page line items |
| order_items | `order_items_product_idx (product_id)` | btree | FK check, "orders containing product" |
| transactions | `transactions_org_occurred_idx (organization_id, occurred_at DESC, id DESC)` | partitioned btree | tenant transaction feed by date range (partition pruning + index) |
| transactions | `transactions_order_idx (order_id, occurred_at DESC)` | partitioned btree | order detail: payments/refunds |
| transactions | `transactions_provider_ref_idx (provider, provider_ref) WHERE provider_ref IS NOT NULL` | partial | provider reconciliation / idempotent webhook replay |
| transactions | `transactions_occurred_brin (occurred_at)` BRIN `pages_per_range=32` | BRIN | wide scans, retention drops |
| order_events | `order_events_order_idx (order_id, occurred_at DESC)` | partitioned btree | order timeline |
| order_events | `order_events_org_occurred_idx (organization_id, occurred_at DESC, id DESC)` | partitioned btree | tenant event feed |
| order_events | `order_events_type_occurred_idx (event_type, occurred_at DESC)` | partitioned btree | type-filtered scans |
| audit_logs | `audit_logs_org_created_idx`, `audit_logs_user_created_idx`, `audit_logs_subject_idx` | partitioned btree | tenant / user / subject investigations |
| failed_jobs | `failed_jobs_failed_at_idx (failed_at DESC)` | btree | `goisan queue:failed` |

Design rules applied: (1) composite indexes put equality columns first, range/sort columns last; (2) list queries use keyset pagination on `(placed_at DESC, id DESC)` so the index is usable without an offset scan; (3) partial indexes keep `deleted_at IS NULL` hot paths small; (4) BRIN is used in addition to — not instead of — btree for wide range scans; (5) every index above names a query; unused indexes are removed.

## 1.5 Partitioning plan

| Table | Partition key | Granularity | Partition PK | Retention (Postgres) |
|---|---|---|---|---|
| `transactions` | `occurred_at` | monthly `RANGE` | `(id, occurred_at)` | 14 months hot; older months `DETACH` → archive (Parquet/S3) → `DROP` |
| `order_events` | `occurred_at` | monthly `RANGE` | `(id, occurred_at)` | 12 months hot; `DROP` after ClickHouse TTL is the durable copy |
| `audit_logs` | `created_at` | monthly `RANGE` | `(id, created_at)` | 24 months hot; archive then `DROP` |
| `orders`, `order_items` | — (not partitioned) | n/a | `id` | permanent (financial record) |

- Partitions are created by `ensure_monthly_partitions(parent, months_back, months_ahead)` (utility migration + daily scheduler job `db:ensure-partitions` with `(0, 3)`). There is **no DEFAULT partition** so a missing partition fails the insert loudly instead of accumulating rows that block future `CREATE TABLE ... PARTITION OF`.
- Migration `0007/0008/0009` pre-create 24 months back + 3 ahead so seeding/backfill works out of the box.
- Partition pruning is verified in tests: `EXPLAIN SELECT ... WHERE occurred_at >= $1 AND occurred_at < $2` must list only the relevant `transactions_pYYYYMM` children.
- Detach procedure: `ALTER TABLE transactions DETACH PARTITION transactions_p202401;` → export → `DROP TABLE transactions_p202401;` (also removes its indexes).

## 1.6 What lives in Postgres vs what is replicated

| Table | In Postgres | Replicated to ClickHouse | Why |
|---|---|---|---|
| `organizations` | ✅ | ✅ `analytics.dim_organizations` (batch) | tenant dimension for dashboards |
| `users` | ✅ | ❌ (only `actor_user_id` integer flows via `order_events`) | PII/credentials stay in OLTP |
| `memberships`, `personal_access_tokens`, `failed_jobs`, `etl_watermarks` | ✅ | ❌ | auth/ops data, never analytical |
| `audit_logs` | ✅ | ❌ | security boundary; queried in Postgres by index only |
| `customers` | ✅ | ✅ `analytics.dim_customers` (batch, no `email` — PII stripped; only id, org, country, status, name) | country/status segmentation without exposing PII |
| `products` | ✅ | ✅ `analytics.dim_products` (batch) | product/category dimension |
| `orders` | ✅ | ✅ `analytics.orders` (CDC) | revenue/status/funnel analytics |
| `order_items` | ✅ | ✅ `analytics.order_items` denormalized (CDC join with product/customer attributes as-of-order) | top products, category/country revenue |
| `transactions` | ✅ | ✅ `analytics.transactions` (CDC) | payment health, refund rate, cash movement |
| `order_events` | ✅ | ✅ `analytics.order_events` (CDC) | funnel timing, operational analytics |

**Postgres aggregates permitted:** `COUNT(*)` of an order's items, `EXISTS` checks, `SELECT … WHERE id = $1`, `SELECT … ORDER BY placed_at DESC, id DESC LIMIT n` (keyset). **Forbidden in Postgres:** every query Q1–Q10 in the Design Doc §4 (revenue trends, top products, status rollups, LTV, payment health, hourly volume, etc.).

## 1.7 Referential actions summary

| FK | ON DELETE | Rationale |
|---|---|---|
| `memberships.organization_id`, `memberships.user_id` | CASCADE | membership is join data |
| `customers.organization_id`, `products.organization_id`, `orders.organization_id` | CASCADE | tenant deletion purges tenant data |
| `orders.customer_id` | RESTRICT | cannot lose the payer of historical orders |
| `order_items.order_id` | CASCADE | lines belong to the order |
| `order_items.product_id` | RESTRICT | cannot orphan historical lines |
| `transactions.order_id`, `transactions.customer_id` | RESTRICT | ledger is immutable history |
| `order_events.order_id`, `order_events.organization_id` | CASCADE | event belongs to order/tenant |
| `order_events.actor_user_id`, `audit_logs.user_id`, `audit_logs.organization_id` | SET NULL | preserve history after actor/tenant removal |

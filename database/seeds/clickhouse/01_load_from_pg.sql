-- Gate D: load ClickHouse from the generated Postgres data (bench/dev only).
-- State goes through the stg_* tables, so the 0008 CDC MVs are exercised exactly as in production.
-- Events are derived the same way the Section 3 backfill does it (deterministic event ids).
SET max_partitions_per_insert_block = 1000;
SET max_memory_usage = 8000000000;

-- ---------- state (via stg_* -> MVs -> dim_* / raw_*)
INSERT INTO altamkeen.stg_associations (id, code, name_ar, default_currency, timezone, status, created_at, updated_at, deleted_at, __lsn, __deleted, __source_ts_ms)
SELECT id, code, name_ar, default_currency, timezone, status,
       toString(toTimeZone(created_at, 'UTC')), toString(toTimeZone(updated_at, 'UTC')), NULL, 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'associations', 'bench_export', 'bench_export');

INSERT INTO altamkeen.stg_donation_causes (id, association_id, title_ar, title_en, category, target_amount_minor, currency, status, starts_at, ends_at, updated_at, deleted_at, __lsn, __deleted, __source_ts_ms)
SELECT id, association_id, title_ar, title_en, category, target_amount_minor, currency, status,
       toString(toTimeZone(starts_at, 'UTC')), toString(toTimeZone(ends_at, 'UTC')), toString(toTimeZone(updated_at, 'UTC')), NULL, 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'donation_causes', 'bench_export', 'bench_export');

INSERT INTO altamkeen.stg_marketers (id, association_id, status, created_at, updated_at, deleted_at, __lsn, __deleted, __source_ts_ms)
SELECT id, association_id, status, toString(toTimeZone(created_at, 'UTC')), toString(toTimeZone(updated_at, 'UTC')), NULL, 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'marketers', 'bench_export', 'bench_export');

INSERT INTO altamkeen.stg_donors (id, association_id, donor_type, country, city, is_anonymous, kyc_level, acquisition_channel, erased_at, created_at, updated_at, deleted_at, __lsn, __deleted, __source_ts_ms)
SELECT id, association_id, donor_type, country, city, is_anonymous, kyc_level, acquisition_channel, NULL,
       toString(toTimeZone(created_at, 'UTC')), toString(toTimeZone(updated_at, 'UTC')), NULL, 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'donors', 'bench_export', 'bench_export');

INSERT INTO altamkeen.stg_donation_bonds (id, association_id, donor_id, cause_id, marketer_id, bond_number, channel, amount_minor, currency, status, issued_at, paid_at, cancelled_at, refunded_at, updated_at, __lsn, __deleted, __source_ts_ms)
SELECT id, association_id, donor_id, cause_id, marketer_id, bond_number, channel, amount_minor, currency, status,
       toString(toTimeZone(issued_at, 'UTC')), toString(toTimeZone(paid_at, 'UTC')), toString(toTimeZone(cancelled_at, 'UTC')),
       toString(toTimeZone(refunded_at, 'UTC')), toString(toTimeZone(updated_at, 'UTC')), 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'donation_bonds', 'bench_export', 'bench_export');

INSERT INTO altamkeen.stg_payments (id, created_at, association_id, bond_id, kind, parent_payment_id, method, provider, status, amount_minor, currency, failure_code, updated_at, __lsn, __deleted, __source_ts_ms)
SELECT id, toString(toTimeZone(created_at, 'UTC')), association_id, bond_id, kind, parent_payment_id, method, provider, status,
       amount_minor, currency, failure_code, toString(toTimeZone(updated_at, 'UTC')), 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'payments', 'bench_export', 'bench_export');

INSERT INTO altamkeen.stg_commission_entries (id, association_id, marketer_id, bond_id, plan_id, rate_bps, base_amount_minor, amount_minor, currency, status, accrued_at, settled_at, cancelled_at, updated_at, __lsn, __deleted, __source_ts_ms)
SELECT id, association_id, marketer_id, bond_id, plan_id, rate_bps, base_amount_minor, amount_minor, currency, status,
       toString(toTimeZone(accrued_at, 'UTC')), toString(toTimeZone(settled_at, 'UTC')), toString(toTimeZone(cancelled_at, 'UTC')),
       toString(toTimeZone(updated_at, 'UTC')), 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'commission_entries', 'bench_export', 'bench_export');

INSERT INTO altamkeen.stg_refunds (id, association_id, bond_id, reason_code, amount_minor, currency, status, requested_at, processed_at, updated_at, __lsn, __deleted, __source_ts_ms)
SELECT id, association_id, bond_id, reason_code, amount_minor, currency, status,
       toString(toTimeZone(requested_at, 'UTC')), toString(toTimeZone(processed_at, 'UTC')), toString(toTimeZone(updated_at, 'UTC')), 1, 'false', 0
FROM postgresql('postgres:5432', 'altamkeen', 'refunds', 'bench_export', 'bench_export');

-- ---------- bond lines (temporary, for allocations)
DROP TABLE IF EXISTS altamkeen.seed_bond_items;
CREATE TABLE altamkeen.seed_bond_items (association_id UInt64, bond_id UInt64, line_no UInt16, cause_id UInt64, amount_minor Int64)
ENGINE = MergeTree ORDER BY (association_id, bond_id, line_no);
INSERT INTO altamkeen.seed_bond_items
SELECT association_id, bond_id, line_no, cause_id, amount_minor
FROM postgresql('postgres:5432', 'altamkeen', 'bond_items', 'bench_export', 'bench_export');

-- ---------- bond events (one INSERT per issue year keeps blocks and join memory bounded)
INSERT INTO altamkeen.fact_bond_events (association_id, event_type, bond_id, event_at, issued_at, donor_id, cause_id, marketer_id, channel, currency, amount_minor, allocations, event_id)
SELECT b.association_id, ev.1, b.id, assumeNotNull(ev.2), b.issued_at, b.donor_id, b.cause_id, b.marketer_id, b.channel, b.currency, b.amount_minor,
       if(empty(i.allocs), [(b.cause_id, b.amount_minor)], i.allocs),
       reinterpretAsUUID(MD5(concat('bond:', toString(b.id), ':', ev.1)))
FROM altamkeen.raw_donation_bonds AS b
ARRAY JOIN arrayFilter(t -> isNotNull(t.2), [('issued', toNullable(b.issued_at)), ('paid', b.paid_at), ('cancelled', b.cancelled_at), ('refunded', b.refunded_at)]) AS ev
LEFT JOIN (SELECT association_id, bond_id, arraySort(x -> x.1, groupArray((cause_id, amount_minor))) AS allocs
           FROM altamkeen.seed_bond_items GROUP BY association_id, bond_id) AS i
  ON i.association_id = b.association_id AND i.bond_id = b.id
WHERE toYear(b.issued_at) = 2024;

INSERT INTO altamkeen.fact_bond_events (association_id, event_type, bond_id, event_at, issued_at, donor_id, cause_id, marketer_id, channel, currency, amount_minor, allocations, event_id)
SELECT b.association_id, ev.1, b.id, assumeNotNull(ev.2), b.issued_at, b.donor_id, b.cause_id, b.marketer_id, b.channel, b.currency, b.amount_minor,
       if(empty(i.allocs), [(b.cause_id, b.amount_minor)], i.allocs),
       reinterpretAsUUID(MD5(concat('bond:', toString(b.id), ':', ev.1)))
FROM altamkeen.raw_donation_bonds AS b
ARRAY JOIN arrayFilter(t -> isNotNull(t.2), [('issued', toNullable(b.issued_at)), ('paid', b.paid_at), ('cancelled', b.cancelled_at), ('refunded', b.refunded_at)]) AS ev
LEFT JOIN (SELECT association_id, bond_id, arraySort(x -> x.1, groupArray((cause_id, amount_minor))) AS allocs
           FROM altamkeen.seed_bond_items GROUP BY association_id, bond_id) AS i
  ON i.association_id = b.association_id AND i.bond_id = b.id
WHERE toYear(b.issued_at) = 2025;

INSERT INTO altamkeen.fact_bond_events (association_id, event_type, bond_id, event_at, issued_at, donor_id, cause_id, marketer_id, channel, currency, amount_minor, allocations, event_id)
SELECT b.association_id, ev.1, b.id, assumeNotNull(ev.2), b.issued_at, b.donor_id, b.cause_id, b.marketer_id, b.channel, b.currency, b.amount_minor,
       if(empty(i.allocs), [(b.cause_id, b.amount_minor)], i.allocs),
       reinterpretAsUUID(MD5(concat('bond:', toString(b.id), ':', ev.1)))
FROM altamkeen.raw_donation_bonds AS b
ARRAY JOIN arrayFilter(t -> isNotNull(t.2), [('issued', toNullable(b.issued_at)), ('paid', b.paid_at), ('cancelled', b.cancelled_at), ('refunded', b.refunded_at)]) AS ev
LEFT JOIN (SELECT association_id, bond_id, arraySort(x -> x.1, groupArray((cause_id, amount_minor))) AS allocs
           FROM altamkeen.seed_bond_items GROUP BY association_id, bond_id) AS i
  ON i.association_id = b.association_id AND i.bond_id = b.id
WHERE toYear(b.issued_at) >= 2026;

-- ---------- payment outcomes (terminal statuses only)
INSERT INTO altamkeen.fact_payment_outcomes (association_id, kind, payment_id, event_at, bond_id, method, provider, status, failure_code, currency, amount_minor, event_id)
SELECT association_id, kind, id, updated_at, bond_id, method, provider, status, failure_code, currency, amount_minor,
       reinterpretAsUUID(MD5(concat('payment:', toString(id), ':', toString(status))))
FROM altamkeen.raw_payments
WHERE status IN ('succeeded', 'failed', 'voided');

-- ---------- commission events
INSERT INTO altamkeen.fact_commission_events (association_id, event_type, commission_id, event_at, marketer_id, bond_id, plan_id, rate_bps, base_amount_minor, amount_minor, currency, event_id)
SELECT association_id, ev.1, id, assumeNotNull(ev.2), marketer_id, bond_id, plan_id, rate_bps, base_amount_minor, amount_minor, currency,
       reinterpretAsUUID(MD5(concat('commission:', toString(id), ':', ev.1)))
FROM altamkeen.raw_commission_entries
ARRAY JOIN arrayFilter(t -> isNotNull(t.2), [('accrued', toNullable(accrued_at)), ('settled', settled_at), ('cancelled', cancelled_at)]) AS ev;

-- ---------- audit (PDPL-safe columns only)
INSERT INTO altamkeen.fact_audit (action, id, created_at, association_id, on_behalf_of_association_id, actor_scope, actor_user_id, subject_type, subject_id, request_id, _version)
SELECT action, id, toTimeZone(created_at, 'UTC'), ifNull(association_id, 0), ifNull(on_behalf_of_association_id, 0), actor_scope,
       ifNull(actor_user_id, 0), subject_type, ifNull(subject_id, 0), ifNull(request_id, ''), 1
FROM postgresql('postgres:5432', 'altamkeen', 'audit_logs', 'bench_export', 'bench_export');

-- ---------- FX (bench-only fixed rates; production loads daily, Section 3)
INSERT INTO altamkeen.fx_rates (currency, valid_from, valid_to, rate_to_sar, decimal_places, sar_factor, source, _version) VALUES
  ('SAR', '2020-01-01', '2030-12-31', 1,      2, 1,      'bench-fixed', 1),
  ('USD', '2020-01-01', '2030-12-31', 3.75,   2, 3.75,   'bench-fixed', 1),
  ('YER', '2020-01-01', '2030-12-31', 0.0025, 2, 0.0025, 'bench-fixed', 1);

DROP TABLE altamkeen.seed_bond_items;
SYSTEM RELOAD DICTIONARIES;

-- Cross-check with database/seeds/postgres/04_verify.sql output (same lines, same numbers expected),
-- then R1-style consistency: state vs facts vs rollups, and allocations vs bond amounts.
SELECT 'CH' AS src, status, currency, count() AS bonds, sum(amount_minor) AS amount_minor
FROM altamkeen.raw_donation_bonds FINAL GROUP BY status, currency ORDER BY status, currency FORMAT PrettyCompactMonoBlock;
SELECT 'CH' AS src, kind, status, count() AS payments, sum(amount_minor) AS amount_minor
FROM altamkeen.raw_payments FINAL GROUP BY kind, status ORDER BY kind, status FORMAT PrettyCompactMonoBlock;

SELECT 'check: paid facts = paid rollup' AS check,
       (SELECT sum(amount_minor) FROM altamkeen.fact_bond_events WHERE event_type = 'paid') AS facts,
       (SELECT sum(paid_amount) FROM altamkeen.agg_donations_daily) AS rollup,
       facts = rollup AS ok
FORMAT PrettyCompactMonoBlock;
SELECT 'check: allocations sum = amount' AS check,
       countIf(arraySum(x -> x.2, allocations) != amount_minor) AS bad_events, bad_events = 0 AS ok
FROM altamkeen.fact_bond_events FORMAT PrettyCompactMonoBlock;
SELECT 'check: one event per (bond, type)' AS check,
       count() AS events, uniqExact(bond_id, event_type) AS distinct_keys, events = distinct_keys AS ok
FROM altamkeen.fact_bond_events FORMAT PrettyCompactMonoBlock;
SELECT 'check: no PII columns in CH' AS check, count() AS pii_columns, pii_columns = 0 AS ok
FROM system.columns
WHERE database = 'altamkeen' AND name IN ('display_name','full_name','phone','email','organization_cr','ip','user_agent','changes','reason_note')
FORMAT PrettyCompactMonoBlock;

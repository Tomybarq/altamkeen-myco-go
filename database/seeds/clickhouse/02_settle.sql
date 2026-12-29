-- Bring the rollups to the merged steady state production reaches in the background,
-- so the benchmark measures dashboards, not a fresh-load artefact. Timings are recorded too.
OPTIMIZE TABLE altamkeen.agg_donations_daily FINAL;
OPTIMIZE TABLE altamkeen.agg_cause_daily FINAL;
OPTIMIZE TABLE altamkeen.agg_bond_funnel_daily FINAL;
OPTIMIZE TABLE altamkeen.agg_payment_outcomes_hourly FINAL;
OPTIMIZE TABLE altamkeen.agg_payment_outcomes_daily FINAL;
OPTIMIZE TABLE altamkeen.agg_donor_activity FINAL;
OPTIMIZE TABLE altamkeen.agg_marketer_daily FINAL;
OPTIMIZE TABLE altamkeen.agg_audit_hourly FINAL;
SELECT table, sum(rows) AS rows, formatReadableSize(sum(data_compressed_bytes)) AS compressed,
       formatReadableSize(sum(data_uncompressed_bytes)) AS uncompressed,
       round(sum(data_uncompressed_bytes) / sum(data_compressed_bytes), 1) AS ratio, count() AS parts
FROM system.parts WHERE database = 'altamkeen' AND active
GROUP BY table ORDER BY sum(data_compressed_bytes) DESC
FORMAT PrettyCompactMonoBlock;

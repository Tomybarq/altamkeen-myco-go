-- olapguard:allow-file seed verification (bench/dev only)
-- Hard invariants on the generated data. Any failure raises and stops the Gate D script.
\set ON_ERROR_STOP on
\timing on
SELECT 'donation_bonds' AS t, count(*) FROM donation_bonds UNION ALL SELECT 'bond_items', count(*) FROM bond_items
UNION ALL SELECT 'payments', count(*) FROM payments UNION ALL SELECT 'refunds', count(*) FROM refunds
UNION ALL SELECT 'commission_entries', count(*) FROM commission_entries UNION ALL SELECT 'audit_logs', count(*) FROM audit_logs
UNION ALL SELECT 'donors', count(*) FROM donors;

DO $$
DECLARE c seed.config; v bigint;
BEGIN
  SELECT * INTO c FROM seed.config;

  SELECT count(*) INTO v FROM donation_bonds;
  IF v <> c.bonds THEN RAISE EXCEPTION 'bonds: expected %, got %', c.bonds, v; END IF;

  SELECT count(*) INTO v FROM (
    SELECT i.association_id, i.bond_id FROM bond_items i
    JOIN donation_bonds b ON b.association_id = i.association_id AND b.id = i.bond_id
    GROUP BY i.association_id, i.bond_id, b.amount_minor, b.cause_id
    HAVING sum(i.amount_minor) <> b.amount_minor OR b.cause_id IS NOT NULL) x;
  IF v <> 0 THEN RAISE EXCEPTION 'bond_items: % bonds out of balance', v; END IF;

  SELECT count(*) INTO v FROM (
    SELECT b.association_id FROM donation_bonds b
    JOIN bond_number_sequences s USING (association_id)
    GROUP BY b.association_id, s.last_value
    HAVING count(*) <> s.last_value
        OR max(right(b.bond_number, 10)::bigint) <> s.last_value
        OR count(DISTINCT b.bond_number) <> count(*)) x;
  IF v <> 0 THEN RAISE EXCEPTION 'bond numbers: % associations not gapless', v; END IF;

  SELECT count(*) INTO v FROM payments_default;
  IF v <> 0 THEN RAISE EXCEPTION 'payments: % rows fell into the default partition', v; END IF;

  SELECT count(*) INTO v FROM donation_bonds b
  WHERE b.status IN ('paid','refunded')
    AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.association_id = b.association_id AND p.bond_id = b.id
                     AND p.kind = 'charge' AND p.status = 'succeeded');
  IF v <> 0 THEN RAISE EXCEPTION 'payments: % paid bonds without a successful charge', v; END IF;

  RAISE NOTICE 'seed verification passed';
END $$;

-- Totals printed for the ClickHouse cross-check (03_verify.sql in ClickHouse prints the same lines)
SELECT 'PG' AS src, status, currency, count(*) AS bonds, sum(amount_minor) AS amount_minor
FROM donation_bonds GROUP BY status, currency ORDER BY status, currency;
SELECT 'PG' AS src, kind, status, count(*) AS payments, sum(amount_minor) AS amount_minor
FROM payments GROUP BY kind, status ORDER BY kind, status;

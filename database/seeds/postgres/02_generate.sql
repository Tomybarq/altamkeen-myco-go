-- olapguard:allow-file seed tooling (bench/dev only, never shipped in the app)
-- Bulk generator: bonds, bond_items, payments, refunds, commission_entries, audit_logs.
-- Chunked by bond id; each chunk commits, so a crash resumes from seed.progress.
\set ON_ERROR_STOP on

-- Partitions covering the generated history (pg_partman only premakes around now()).
SELECT partman.create_partition_time('public.payments',
  ARRAY(SELECT generate_series(date_trunc('month', c.start_at) - interval '1 month',
                               date_trunc('month', c.end_at) + interval '1 month', interval '1 month'))::timestamptz[])
FROM seed.config c;
SELECT partman.create_partition_time('public.audit_logs',
  ARRAY(SELECT generate_series(date_trunc('month', c.end_at) - interval '25 months',
                               date_trunc('month', c.end_at) + interval '1 month', interval '1 month'))::timestamptz[])
FROM seed.config c;

-- The per-line balance check is a deferred per-row trigger: replaced by 04_verify for bulk loads.
ALTER TABLE bond_items DISABLE TRIGGER bond_items_balance;

CREATE TABLE IF NOT EXISTS seed.progress (last_bond_id bigint NOT NULL);
INSERT INTO seed.progress SELECT 0 WHERE NOT EXISTS (SELECT 1 FROM seed.progress);

CREATE UNLOGGED TABLE IF NOT EXISTS seed.tmp_bonds (
  id bigint PRIMARY KEY, aid int, donor_id bigint, cause_id bigint, multi boolean, marketer_id bigint,
  channel text, amount bigint, currency char(3), status text, issued_at timestamptz, paid_at timestamptz,
  cancelled_at timestamptz, refunded_at timestamptz, method text, provider text, failed boolean,
  failure_code text, voided boolean, seq bigint);

CREATE OR REPLACE PROCEDURE seed.generate_chunk(p_from bigint, p_to bigint)
LANGUAGE plpgsql AS $$
DECLARE c seed.config;
BEGIN
  SELECT * INTO c FROM seed.config;
  TRUNCATE seed.tmp_bonds;

  INSERT INTO seed.tmp_bonds
  WITH g AS (
    SELECT id, seed.bond_assoc(id) AS aid,
           c.start_at + ((id - 1) * extract(epoch FROM c.end_at - c.start_at)::bigint / c.bonds) * interval '1 second' AS issued_at,
           seed.h(id, 48271) % 100      AS s,
           seed.h(id, 16807) % 100      AS mc,
           seed.h(id, 69069) % 100 < 30 AS has_mkt
    FROM generate_series(p_from, p_to) id
  ), st AS (
    SELECT g.*,
      CASE
        WHEN s < 80 THEN 'paid'
        WHEN s < 82 THEN CASE WHEN issued_at + interval '3 days 2 hours' < c.end_at THEN 'refunded' ELSE 'paid' END
        WHEN s < 90 THEN CASE WHEN issued_at + interval '2 days' < c.end_at THEN 'cancelled' ELSE 'issued' END
        ELSE CASE WHEN issued_at >= c.end_at - interval '7 days' THEN 'issued' ELSE 'cancelled' END
      END AS status,
      CASE WHEN aid % 10 = 0 THEN 'YER' WHEN seed.h(id, 7) % 100 < 3 THEN 'USD' ELSE 'SAR' END AS currency,
      seed.pick(ARRAY['web','web','web','mobile','mobile','api','pos','field','bank_transfer'], seed.h(id, 13)) AS channel
    FROM g
  ), m AS (
    SELECT st.*,
      CASE WHEN channel = 'bank_transfer' THEN 'bank_transfer'
           ELSE seed.pick(ARRAY['mada','mada','card','apple_pay','apple_pay','stc_pay','sadad','wallet','cash'], seed.h(id, 17)) END AS method
    FROM st
  )
  SELECT m.id, m.aid,
         (m.aid - 1)::bigint * c.donors_per_assoc + 1 + seed.h(m.id, 40503) % c.donors_per_assoc,
         CASE WHEN m.mc < 25 THEN NULL ELSE (m.aid - 1)::bigint * c.causes_per_assoc + 1 + seed.h(m.id, 31) % c.causes_per_assoc END,
         m.mc < 15,
         CASE WHEN m.has_mkt THEN (m.aid - 1)::bigint * c.marketers_per_assoc + 1 + m.id % c.marketers_per_assoc END,
         m.channel,
         1000 * (1 + seed.h(m.id, 22695477) % 500)
           * CASE WHEN seed.h(m.id, 1103515245) % 1000 = 0 THEN 100 ELSE 1 END
           * CASE WHEN m.currency = 'YER' THEN 150 ELSE 1 END,
         m.currency, m.status, m.issued_at,
         CASE WHEN m.status IN ('paid','refunded') THEN m.issued_at + (seed.h(m.id, 69621) % 7200) * interval '1 second' END,
         CASE WHEN m.status = 'cancelled' THEN m.issued_at + interval '2 days' END,
         CASE WHEN m.status = 'refunded' THEN m.issued_at + (seed.h(m.id, 69621) % 7200) * interval '1 second' + interval '3 days' END,
         m.method,
         CASE m.method WHEN 'mada' THEN seed.pick(ARRAY['moyasar','hyperpay'], m.id) WHEN 'card' THEN seed.pick(ARRAY['moyasar','hyperpay'], m.id)
                       WHEN 'apple_pay' THEN 'moyasar' WHEN 'stc_pay' THEN 'stcpay' WHEN 'sadad' THEN 'sadad'
                       WHEN 'bank_transfer' THEN 'bank' WHEN 'wallet' THEN 'wallet' ELSE 'cash' END,
         seed.h(m.id, 279470273) % 100 < 37 AND m.method NOT IN ('cash','bank_transfer'),
         seed.pick(ARRAY['insufficient_funds','card_declined','3ds_failed','expired_card','timeout','do_not_honor'], m.id / 3),
         m.status = 'cancelled' AND m.id % 2 = 0,
         row_number() OVER (PARTITION BY m.aid ORDER BY m.id) + coalesce(s.last_value, 0)
  FROM m LEFT JOIN bond_number_sequences s ON s.association_id = m.aid;

  INSERT INTO bond_number_sequences (association_id, last_value)
  SELECT aid, max(seq) FROM seed.tmp_bonds GROUP BY aid
  ON CONFLICT (association_id) DO UPDATE SET last_value = EXCLUDED.last_value;

  INSERT INTO donation_bonds (id, public_id, association_id, donor_id, cause_id, marketer_id, bond_number, channel,
                              amount_minor, currency, status, issued_at, paid_at, cancelled_at, refunded_at,
                              version, created_at, updated_at)
  OVERRIDING SYSTEM VALUE
  SELECT b.id, md5('bond' || b.id)::uuid, b.aid, b.donor_id, b.cause_id, b.marketer_id,
         format('BND-%s-%s', 'AS' || lpad(b.aid::text, 3, '0'), lpad(b.seq::text, 10, '0')),
         b.channel, b.amount, b.currency, b.status, b.issued_at, b.paid_at, b.cancelled_at, b.refunded_at,
         CASE b.status WHEN 'issued' THEN 1 WHEN 'refunded' THEN 3 ELSE 2 END,
         b.issued_at, coalesce(b.refunded_at, b.paid_at, b.cancelled_at, b.issued_at)
  FROM seed.tmp_bonds b ORDER BY b.id;

  -- 15% multi-line bonds: 2 or 3 lines, distinct causes, lines sum exactly to the bond amount
  INSERT INTO bond_items (association_id, bond_id, cause_id, line_no, amount_minor, created_at)
  SELECT b.aid, b.id,
         (b.aid - 1)::bigint * c.causes_per_assoc + 1 + (b.id + j * 7) % c.causes_per_assoc,
         j + 1,
         CASE WHEN j < n - 1 THEN b.amount / n ELSE b.amount - (n - 1) * (b.amount / n) END,
         b.issued_at
  FROM seed.tmp_bonds b
  CROSS JOIN LATERAL (SELECT 2 + (b.id % 2)::int AS n) k
  CROSS JOIN LATERAL generate_series(0, k.n - 1) j
  WHERE b.multi;

  -- payments: ids 3b-1 (failed attempt), 3b (successful charge), 3b-2 (refund or void)
  INSERT INTO payments (id, public_id, association_id, bond_id, kind, parent_payment_id, parent_created_at, method,
                        provider, provider_ref, status, amount_minor, currency, failure_code, created_at, updated_at)
  OVERRIDING SYSTEM VALUE
  SELECT p.pid, md5('pay' || p.pid)::uuid, b.aid, b.id, p.kind, p.parent_id, p.parent_at, b.method, b.provider,
         CASE WHEN b.method <> 'cash' THEN 'tx_' || p.pid END,
         p.status, b.amount, b.currency, p.failure_code, p.at, p.at
  FROM seed.tmp_bonds b
  CROSS JOIN LATERAL (VALUES
    (3 * b.id - 1, 'charge', NULL::bigint, NULL::timestamptz, 'failed', b.failure_code, b.issued_at + interval '30 seconds',
       b.failed AND b.status <> 'issued'),
    (3 * b.id,     'charge', NULL, NULL, 'succeeded', NULL, b.paid_at, b.status IN ('paid','refunded')),
    (3 * b.id - 2, 'refund', 3 * b.id, b.paid_at, 'succeeded', NULL, b.refunded_at, b.status = 'refunded'),
    (3 * b.id - 2, 'charge', NULL, NULL, 'voided', NULL, b.issued_at + interval '60 seconds', b.voided)
  ) AS p(pid, kind, parent_id, parent_at, status, failure_code, at, include)
  WHERE p.include;

  INSERT INTO refunds (id, public_id, association_id, bond_id, requested_by_user_id, approved_by_user_id, reason_code,
                       amount_minor, currency, status, refund_payment_id, refund_payment_created_at,
                       requested_at, decided_at, processed_at, created_at, updated_at)
  OVERRIDING SYSTEM VALUE
  SELECT b.id, md5('refund' || b.id)::uuid, b.aid, b.id, (b.aid - 1) * 2 + 2, (b.aid - 1) * 2 + 1,
         seed.pick(ARRAY['donor_request','donor_request','duplicate','error','other'], b.id),
         b.amount, b.currency, 'processed', 3 * b.id - 2, b.refunded_at,
         b.refunded_at - interval '1 day', b.refunded_at - interval '12 hours', b.refunded_at,
         b.refunded_at - interval '1 day', b.refunded_at
  FROM seed.tmp_bonds b WHERE b.status = 'refunded';

  INSERT INTO commission_entries (id, public_id, association_id, marketer_id, bond_id, plan_id, rate_bps,
                                  base_amount_minor, amount_minor, currency, status, accrued_at, settled_at,
                                  cancelled_at, settlement_ref, created_at, updated_at)
  OVERRIDING SYSTEM VALUE
  SELECT b.id, md5('comm' || b.id)::uuid, b.aid, b.marketer_id, b.id, b.aid, r.rate, b.amount,
         (b.amount * r.rate) / 10000, b.currency, x.status, b.paid_at, x.settled_at,
         b.refunded_at, CASE WHEN x.status = 'settled' THEN 'STL-' || b.aid || '-' || to_char(x.settled_at, 'YYYYMM') END,
         b.paid_at, coalesce(x.settled_at, b.refunded_at, b.paid_at)
  FROM seed.tmp_bonds b
  CROSS JOIN LATERAL (SELECT CASE WHEN b.aid % 5 = 0 THEN 300 ELSE 250 END AS rate) r
  CROSS JOIN LATERAL (SELECT
      CASE WHEN b.status = 'refunded' THEN 'cancelled'
           WHEN b.paid_at < c.end_at - interval '60 days' THEN 'settled' ELSE 'accrued' END AS status,
      CASE WHEN b.status = 'paid' AND b.paid_at < c.end_at - interval '60 days'
           THEN date_trunc('month', b.paid_at) + interval '1 month 5 days' END AS settled_at) x
  WHERE b.marketer_id IS NOT NULL AND b.status IN ('paid','refunded');

  -- audit: 1 in 5 bonds (last 24 months) + rare operator access
  INSERT INTO audit_logs (association_id, actor_user_id, actor_scope, on_behalf_of_association_id, action,
                          subject_type, subject_id, request_id, created_at)
  SELECT b.aid, (b.aid - 1) * 2 + 2, 'association', NULL, 'bond.issued', 'donation_bond', b.id, 'req-' || b.id, b.issued_at
  FROM seed.tmp_bonds b WHERE b.id % 5 = 0 AND b.issued_at >= c.end_at - interval '24 months'
  UNION ALL
  SELECT NULL, c.associations * 2 + 1 + (b.id % 3)::int, 'platform', b.aid, 'bond.viewed', 'donation_bond', b.id,
         'ops-' || b.id, b.issued_at + interval '1 day'
  FROM seed.tmp_bonds b WHERE b.id % 997 = 0 AND b.issued_at >= c.end_at - interval '24 months';

  UPDATE seed.progress SET last_bond_id = p_to;
END $$;

CREATE OR REPLACE PROCEDURE seed.generate_all()
LANGUAGE plpgsql AS $$
DECLARE c seed.config; v_from bigint; v_to bigint; t0 timestamptz;
BEGIN
  SELECT * INTO c FROM seed.config;
  SELECT last_bond_id + 1 INTO v_from FROM seed.progress;
  WHILE v_from <= c.bonds LOOP
    v_to := least(v_from + c.chunk - 1, c.bonds);
    t0 := clock_timestamp();
    CALL seed.generate_chunk(v_from, v_to);
    COMMIT;
    RAISE NOTICE 'bonds % .. % done in %', v_from, v_to, clock_timestamp() - t0;
    v_from := v_to + 1;
  END LOOP;
END $$;

CALL seed.generate_all();

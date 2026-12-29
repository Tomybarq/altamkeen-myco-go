SELECT uniqExact(donor_id) AS donors FROM altamkeen.fact_bond_events WHERE association_id = 1 AND event_type = 'paid' AND event_date BETWEEN toDate('2026-01-01') AND toDate('2026-12-26')

# ADR-0002: ClickHouse analytics adapter reads the frozen rollups; migration 0009

- Status: Accepted (user chose option 1 on 2026-12-28)
- Context: Section 5 (data access layer), after Gate D (ADR-0001)

## Context

The existing adapter `internal/analytics/clickhouse/queries.go` read a database named
`analytics` and raw tables with `FINAL`. The frozen design (DB-DESIGN-v1) has database
`altamkeen` and pre-aggregated `agg_*` rollups fed by materialized views; Gate D measured
those, not raw scans. At 10M bonds the raw `FINAL` path would miss the 50 ms dashboard target.

The dashboard contract `app/contracts/analytics.go` (`AnalyticsRepository`, Q1 to Q10) is kept
unchanged. Some of its fields are not carried by the frozen rollups.

## Decision

1. `queries.go` is rewritten. `repo.go`, `connect.go`, scanners and the contract are untouched.
2. Sources per query:

| Query | Source |
|---|---|
| Q1 daily / monthly | `agg_donations_daily` |
| Q2 causes, cause by id | `agg_cause_daily` + `dict_cause` (net of refunds, in the cause currency) |
| Q3 funnel | **new** `agg_bond_funnel_v2` (by issue day, with refunds, money, time-to-pay sum) |
| Q4 stats | `agg_donations_daily` (t-digest) + min/max by primary-key prefix scan of `fact_bond_events` |
| Q5 payment health | `agg_payment_outcomes_hourly` |
| Q6 refunds | `raw_refunds FINAL` (status lifecycle, ~2% of bonds) + `agg_payment_outcomes_daily` |
| Q7 cohorts | **new** `agg_donor_monthly` |
| Q8 active / new donors | `agg_donations_daily` + `agg_donor_activity` |
| Q9 marketers | `agg_marketer_daily`; `entries` = accruals by prefix scan of `fact_commission_events` |
| Q10 audit | `agg_audit_hourly` |
| Q10 operator access | `fact_audit FINAL`, platform scope, time-bounded |

3. Money is returned in the association's default currency, converted per day through
   `dict_fx` in Decimal128 (never Float). Q4 percentiles, min and max use donations already in
   that currency only (merged t-digests cannot be converted). Q2 uses the cause's currency.
4. Person names never come from ClickHouse (PDPL). `MarketerPerformance.MarketerName` is empty;
   the application fills it from Postgres with one bounded `IN (...)` lookup (<= 100 ids).
5. No alias reuses an aggregated column name (the Q3 `Code 184` failure in Gate D).
6. Migration `0009_dashboard_rollups` adds two tables and two MVs and backfills them from the facts.
   Frozen 0001 to 0008 are not edited. The old `agg_bond_funnel_daily` stays (bench Q3 uses it)
   and can be dropped in a later migration.

## Consequences

- Production backfill must run with the Kafka Connect sink paused, otherwise events inserted
  between the MV creation and the backfill are counted twice. Fresh databases: no-op.
- `dict_fx` must cover every currency and day in range; a missing source rate counts as 0.
  R1 reconciliation should flag FX gaps.
- Q3-V2 and Q7-V2 are added to `bench/clickhouse` and must be measured with the rest at
  staging scale (ADR-0001). Q4 and Q9 now include a bounded fact scan: re-measure at c=8.
- The Snowflake adapter (`internal/analytics/snowflake`) is outside the design; it is left as is
  and not wired in production.

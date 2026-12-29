# ADR-0004: Redis cache in front of analytics, per-query max_threads, Q7 finding

Status: Accepted (workstation evidence; re-judge on staging per ADR-0001)
Date: 2026-12-29

## Context

Gate D asks association dashboards for p95 <= 50 ms and platform views for
p95 <= 150 ms at concurrency 8. Section 5 part 1 moved every catalog query onto
rollups. A Go-side load test (internal/analytics/clickhouse,
TestCatalogConcurrency, 8 workers x 30 calls, 20 associations, 3-month window)
on the 8 vCPU Windows workstation (ClickHouse in Docker/WSL2) gave p95 of
118-346 ms with the server default max_threads (one thread per core), while
each query reads only 2k-77k rollup rows. ClickHouse was CPU-bound (~580%),
with ~21% system time from the VM.

Q7 (donor retention) returned 0 rows for a 12-month window. The bench
generator gives every donor a first payment between Jan and May 2024, so no
cohort starts in the last 12 months: the query is correct, the data is not
representative. A 36-month window returns 166 cohort rows with consistent
retention (TestDonorRetentionWideWindow).

## Decision

1. Every analytics query carries max_threads = 2 (clickhouse.DefaultMaxThreads,
   overridable with WithMaxThreads). Settings are attached once in begin();
   finalContext no longer attaches its own map, because ch.WithSettings
   replaces rather than merges.
2. Dashboards read through internal/analytics/cache: a read-through decorator
   of contracts.AnalyticsRepository backed by Redis (RedisStore over go-redis
   v9). Keys: ana:v1:{a<association>|platform}:{method}:{sha256(args)[:12]}.
   Ranges are truncated to the minute first, so time.Now() callers share an
   entry. TTL 60 s by default, 10 min for monthly series and retention, 30 s
   for the cause progress bar and operator access. Singleflight collapses
   concurrent misses; Redis errors fail open to ClickHouse. Validation runs
   before the cache, so an invalid or unscoped request never creates a key.
3. The generator should spread first payments across the whole range before
   the staging run, so Q7 is exercised with a 12-month window.

## Results on the workstation (c=8, warm, Go client, p95 ms)

| Query | default threads | max_threads=2 |
|---|---|---|
| Q1 daily | 175 | 173 |
| Q1 monthly | 129 | 135 |
| Q2 causes | 139 | 118 |
| Q3 funnel | 254 | 143 |
| Q4 stats | 346 | 136 |
| Q5 payment health | 305 | 178 |
| Q6 refunds | 536 | 165 |
| Q7 retention (36 m) | 940 | 209 |
| Q8 active donors | 318 | 159 |
| Q9 marketers | 383 | 161 |
| Q10 audit | 261 | 95 |
| Q10 operator (platform) | 389 | 191 |

Server-side (system.query_log) with max_threads=2: avg 65 ms, p95 114 ms.
clickhouse-benchmark Q3-V2 at c=8: p95 220 ms (8 threads) -> 89 ms (2 threads).

## Consequences

- The 50 ms target is still not met on this workstation for an uncached call;
  with the cache, a repeated dashboard load is a Redis GET. The cold-call
  target is re-judged on staging (ADR-0001), on Linux without the WSL2 layer.
- Q9 needs no new migration: with capped threads it is in line with the
  other queries; its fact scan reads ~13k rows.
- Result struct changes must bump the cache prefix (WithPrefix).
- Cached numbers can be up to one TTL old; the cause progress bar is 30 s.

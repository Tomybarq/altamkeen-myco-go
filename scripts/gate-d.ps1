# Gate D: bring up Postgres 16 + ClickHouse 24, apply all migrations, generate the dataset,
# load ClickHouse, verify both sides, then benchmark. Needs only Docker Desktop.
#
#   .\scripts\gate-d.ps1 -Scale 0.01          # smoke test: 100k bonds, ~2-5 minutes
#   .\scripts\gate-d.ps1                      # full: 10M bonds / ~12M payments
#   .\scripts\gate-d.ps1 -Reset               # wipe volumes first
#   .\scripts\gate-d.ps1 -BenchOnly           # re-run benchmarks on existing data
#
# Results: bench\results\ (summary.md, timings.csv, raw outputs).
param(
  [double]$Scale = 1.0,
  [int]$Duration = 60,
  [int]$Clients = 16,
  [switch]$Reset,
  [switch]$BenchOnly
)
$ErrorActionPreference = "Stop"
$Root    = Resolve-Path "$PSScriptRoot\.."
$Compose = "$Root\deploy\bench\docker-compose.bench.yml"
$Results = "$Root\bench\results"
$Pg = "altamkeen-pg"; $Ch = "altamkeen-ch"; $ChPw = "bench_ch"
New-Item -ItemType Directory -Force $Results | Out-Null

$Bonds = [int64][math]::Round(10000000 * $Scale)
$Dpa   = [int][math]::Max(100, [math]::Round(40000 * $Scale))
$Timings = "$Results\timings.csv"
if (-not $BenchOnly) { "step,seconds" | Set-Content -Encoding UTF8 $Timings }

function Step([string]$Name, [scriptblock]$Body) {
  Write-Host "`n=== $Name" -ForegroundColor Cyan
  $sw = [Diagnostics.Stopwatch]::StartNew()
  & $Body
  $sw.Stop()
  "$Name,$([math]::Round($sw.Elapsed.TotalSeconds,1))" | Add-Content -Encoding UTF8 $Timings
  Write-Host ("    {0:n1}s" -f $sw.Elapsed.TotalSeconds)
}
function Check([string]$What) { if ($LASTEXITCODE -ne 0) { throw "failed: $What" } }
function PgSuper([string[]]$a) { docker exec $Pg psql -U postgres -v ON_ERROR_STOP=1 @a; Check "psql $a" }
function PgMig([string[]]$a)   { docker exec $Pg psql -U app_migrator -d altamkeen -v ON_ERROR_STOP=1 @a; Check "psql $a" }
function ChFile([string]$f)    { docker exec $Ch clickhouse-client --password $ChPw --multiquery --queries-file $f; Check "clickhouse $f" }

if (-not $BenchOnly) {
  Step "compose up" {
    if ($Reset) { docker compose -f $Compose down -v }
    docker compose -f $Compose up -d --build; Check "compose up"
    for ($i = 0; $i -lt 60; $i++) {
      docker exec $Ch clickhouse-client --password $ChPw -q "SELECT 1" 2>$null | Out-Null
      if ($LASTEXITCODE -eq 0) { break }; Start-Sleep 2
    }
  }

  Step "pg bootstrap" {
    $exists = docker exec $Pg psql -U postgres -tAc "SELECT 1 FROM pg_roles WHERE rolname = 'app_migrator'"
    if ($exists -ne "1") {
      PgSuper @("-v","db=altamkeen","-v","migrator_pw=migrator","-v","rw_pw=rw","-v","platform_pw=platform",
                "-v","cdc_pw=cdc","-f","/repo/database/bootstrap/00_roles.sql")
      PgSuper @("-d","altamkeen","-f","/repo/deploy/bench/bootstrap-bench.sql")
    }
  }

  Step "pg migrations" {
    Get-ChildItem "$Root\database\migrations\postgres\*.up.sql" | Sort-Object Name | ForEach-Object {
      Write-Host "  -> $($_.Name)"
      PgMig @("-1","-f","/repo/database/migrations/postgres/$($_.Name)")
    }
    # bench_export was granted before the tables existed
    PgSuper @("-d","altamkeen","-c","GRANT SELECT ON ALL TABLES IN SCHEMA public TO bench_export")
  }

  Step "ch migrations" {
    Get-ChildItem "$Root\database\migrations\clickhouse\*.up.sql" | Sort-Object Name | ForEach-Object {
      Write-Host "  -> $($_.Name)"
      ChFile "/repo/database/migrations/clickhouse/$($_.Name)"
    }
    ChFile "/repo/deploy/bench/clickhouse-bench-users.sql"
  }

  Step "pg seed reference ($Bonds bonds, $Dpa donors/association)" {
    PgMig @("-v","bonds=$Bonds","-v","donors_per_assoc=$Dpa","-f","/repo/database/seeds/postgres/00_seed_schema.sql")
    PgMig @("-f","/repo/database/seeds/postgres/01_reference.sql")
  }
  Step "pg generate" { PgMig @("-f","/repo/database/seeds/postgres/02_generate.sql") }
  Step "pg finalize" { PgMig @("-f","/repo/database/seeds/postgres/03_finalize.sql"); PgSuper @("-d","altamkeen","-c","CHECKPOINT") }
  Step "pg verify"   { PgMig @("-f","/repo/database/seeds/postgres/04_verify.sql") | Tee-Object "$Results\pg_verify.txt" }
  Step "pg sizes" {
    docker exec $Pg psql -U postgres -d altamkeen -c "SELECT c.relname, pg_size_pretty(pg_total_relation_size(c.oid)) total, pg_size_pretty(pg_indexes_size(c.oid)) indexes FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relkind IN ('r','p') ORDER BY pg_total_relation_size(c.oid) DESC LIMIT 15" | Tee-Object "$Results\pg_sizes.txt"
  }

  Step "ch load from pg" { ChFile "/repo/database/seeds/clickhouse/01_load_from_pg.sql" }
  Step "ch settle"       { ChFile "/repo/database/seeds/clickhouse/02_settle.sql" | Tee-Object "$Results\ch_sizes.txt" }
  Step "ch verify"       { ChFile "/repo/database/seeds/clickhouse/03_verify.sql" | Tee-Object "$Results\ch_verify.txt" }
}

# ---------------- Benchmarks
$rows = @()
function Pct([string]$prefix) { return (docker exec $Pg bash /repo/bench/postgres/pct.sh $prefix).Trim().Split(" ") }

$pgTargets = [ordered]@{ "read_bond_lookup" = 5; "read_donor_history" = 10; "read_bond_list_page" = 10; "write_issue_and_pay" = 30 }
foreach ($s in $pgTargets.Keys) {
  Step "pgbench $s" {
    docker exec $Pg bash -c "rm -f /results/pg_$s.*"
    docker exec $Pg pgbench -U app_rw altamkeen -n -M prepared -c $Clients -j 4 -T $Duration `
      -D nbonds=$Bonds -D dpa=$Dpa -l --log-prefix=/results/pg_$s -f /repo/bench/postgres/$s.sql 2>&1 |
      Tee-Object "$Results\pgbench_$s.txt"
    Check "pgbench $s"
  }
  $p = Pct "pg_$s"
  $rows += [pscustomobject]@{ store="postgres"; query=$s; conc=$Clients; target_p95_ms=$pgTargets[$s];
    p50_ms=[double]$p[0]; p95_ms=[double]$p[1]; p99_ms=[double]$p[2]; n=[int]$p[3]; pass=([double]$p[1] -le $pgTargets[$s]) }
}

$platform = @("Q1-P","Q10-O","Q11")
$special  = @{ "Q8-X" = 500; "R1" = 30000 }
Get-ChildItem "$Root\bench\clickhouse\*.sql" | Sort-Object Name | ForEach-Object {
  $q = $_.BaseName
  $target = 50; if ($platform -contains $q) { $target = 150 }; if ($special.ContainsKey($q)) { $target = $special[$q] }
  foreach ($c in @(1, 8)) {
    $iters = 300; if ($q -eq "R1") { $iters = 10 }
    $out = docker exec $Ch bash -c "clickhouse benchmark --password $ChPw -i $iters -c $c --delay 0 < /repo/bench/clickhouse/$q.sql 2>&1"
    $out | Set-Content -Encoding UTF8 "$Results\ch_${q}_c$c.txt"
    function Get-P([string]$pct) {
      $m = [regex]::Matches(($out -join "`n"), "(?m)^$pct%\s+([\d.]+) sec")
      if ($m.Count -eq 0) { return [double]::NaN }
      return [math]::Round([double]$m[$m.Count - 1].Groups[1].Value * 1000, 1)
    }
    $p95 = Get-P "95.000"
    $rows += [pscustomobject]@{ store="clickhouse"; query=$q; conc=$c; target_p95_ms=$target;
      p50_ms=(Get-P "50.000"); p95_ms=$p95; p99_ms=(Get-P "99.000"); n=$iters; pass=($p95 -le $target) }
    Write-Host ("  {0,-6} c={1}  p95={2} ms (target {3})" -f $q, $c, $p95, $target)
  }
}

$rows | Export-Csv -NoTypeInformation -Encoding UTF8 "$Results\bench.csv"
$md = @("# Gate D results", "", "Scale: $Scale ($Bonds bonds). Clients (pgbench): $Clients. Duration: ${Duration}s.", "",
        "| store | query | conc | target p95 ms | p50 | p95 | p99 | n | pass |", "|---|---|---|---|---|---|---|---|---|")
foreach ($r in $rows) { $md += "| $($r.store) | $($r.query) | $($r.conc) | $($r.target_p95_ms) | $($r.p50_ms) | $($r.p95_ms) | $($r.p99_ms) | $($r.n) | $($r.pass) |" }
$md | Set-Content -Encoding UTF8 "$Results\summary.md"
$fail = ($rows | Where-Object { -not $_.pass }).Count
Write-Host "`nDone. $($rows.Count) measurements, $fail above target. See bench\results\summary.md" -ForegroundColor Green

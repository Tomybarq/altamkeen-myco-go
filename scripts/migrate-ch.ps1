# Applies ClickHouse migrations in order through a running container (goisan migrate replaces this in Phase 6).
# Usage: .\scripts\migrate-ch.ps1 -Container altamkeen-ch -Password bench_ch
param([string]$Container = "altamkeen-ch", [Parameter(Mandatory=$true)][string]$Password)
$ErrorActionPreference = "Stop"
Get-ChildItem "$PSScriptRoot\..\database\migrations\clickhouse\*.up.sql" | Sort-Object Name | ForEach-Object {
  Write-Host "-> $($_.Name)"
  docker exec $Container clickhouse-client --password $Password --multiquery --queries-file "/repo/database/migrations/clickhouse/$($_.Name)"
  if ($LASTEXITCODE -ne 0) { throw "failed: $($_.Name)" }
}

# Applies Postgres migrations in order (Section 1 only; goisan migrate replaces this in Phase 6).
# Usage: .\scripts\migrate-pg.ps1 -Url "postgres://app_migrator:PW@localhost:5432/altamkeen"
param([Parameter(Mandatory=$true)][string]$Url)
$ErrorActionPreference = "Stop"
Get-ChildItem "$PSScriptRoot\..\database\migrations\postgres\*.up.sql" | Sort-Object Name | ForEach-Object {
  Write-Host "-> $($_.Name)"
  psql $Url -v ON_ERROR_STOP=1 -1 -f $_.FullName
  if ($LASTEXITCODE -ne 0) { throw "failed: $($_.Name)" }
}

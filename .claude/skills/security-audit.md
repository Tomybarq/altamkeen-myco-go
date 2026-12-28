---
name: security-audit
description: Automated pre-merge security review of git diff. Checks server-side RBAC, unvalidated inputs, IDOR/tenancy gaps, financial integrity (idempotency, transactions, isolation, append-only audit, rate snapshots), and Go-specific issues. Outputs severity-ranked findings with file:line, risk, and fix. Read-only; never edits code.
allowed-tools: Bash, Read, Grep, Glob
---

# Security Audit (pre-merge, diff-scoped)

Read-only review. Do not modify files. Review the diff plus surrounding full-file context so every finding is evidence-based.

## 1. Collect the change set
```sh
git fetch origin main --quiet 2>/dev/null || true
BASE=$(git merge-base main HEAD 2>/dev/null || git rev-parse main)
git diff --stat "$BASE"...HEAD
git diff --name-status "$BASE"...HEAD
git diff --unified=80 "$BASE"...HEAD
git status --short
git diff --unified=80            # uncommitted changes
git diff --staged --unified=80   # staged changes
```
Include untracked files from `git ls-files --others --exclude-standard`. For every changed Go/SQL/templ/config file, trace the flow:
route -> middleware -> Request/validation -> controller -> Use Case -> `Authorizer` -> repository/scope -> SQL/Redis transaction.

Run the Go gates (read-only) and treat failures as findings:
```sh
go vet ./...
golangci-lint run --config .golangci.yml
go test ./... -race
```

## 2. Required checks

### A. Missing server-side RBAC
Look for:
- Routes or Use Cases without an `Authorizer` check covering the four roles: `SUPER_ADMIN`, `TAMKEEN_ADMIN_SA`, `TAMKEEN_ADMIN_YE`, `MARKETERS`.
- Role checks only in templates/UI/client; authorization after side effects; default-allow behavior; unknown roles accepted.
- Any `domain` entity importing `Authorizer` (layering violation) or any handler trusting a client-supplied role, scope, or association claim as authorization.
- Role literals other than the four canonical roles.

### B. Unvalidated inputs
Look for:
- Raw `*http.Request` body, `r.FormValue`, `r.URL.Query()`, path parameters, or unmarshalled JSON reaching Use Cases or the database without an `app/Http/Requests` struct.
- `json.NewDecoder(...).Decode(...)` or `json.Unmarshal` directly into DTO/domain models.
- Missing `validate.Struct(...)` (go-playground/validator v10) or ignored validation errors.
- Missing bounds/format checks on money amounts, enums, string lengths, timestamps, UUIDv7/`public_id`, path/query IDs.

### C. IDOR / tenancy gaps
Look for:
- Repository methods missing the mandatory `scope.AssociationID` parameter (and `scope.MarketerID` for marketer-owned data).
- Queries on tenant tables missing an `association_id = $n` (or equivalent organisation) predicate; lookups by `id`/`public_id` alone; bulk updates/deletes without a tenant predicate.
- Controllers bypassing Use Cases to call `pgx`, the ORM, or repositories directly.
- Sequential BIGINT IDs exposed or shared across PostgreSQL and Redis; Redis keys without the association namespace or mixing tenant data.
- Tenant identity taken from request body/query/header instead of the authenticated scope.

### D. Financial integrity
Look for:
- Financial mutations without `request_id` idempotency backed by a UNIQUE constraint inside the same transaction (replay must return the stored response and produce no duplicate side effect).
- Multi-step writes not wrapped in a single transaction; partial commits on error.
- Weak isolation: read-modify-write money transitions must use `SERIALIZABLE` or `SELECT ... FOR UPDATE` (or equivalent row lock).
- `UPDATE`/`DELETE` on append-only `audit_logs` (and other append-only tables); missing audit writes for sensitive mutations.
- Commission math reading mutable current rates instead of a snapshotted rate (`rate_version_id`, or the schema's frozen plan/rate columns).
- Money stored/computed as float or major units; currency mismatch; client-controlled totals.

### E. Go-specific
Look for:
- Ignored `go vet` / `golangci-lint` findings or `-race` failures.
- `context.Context` not propagated through handlers, Use Cases, repositories, SQL/Redis calls (`context.Background()`/`context.TODO()` on request paths, missing `ctx` parameters).
- Raw SQL string concatenation or `fmt.Sprintf` interpolation instead of parameterized queries.
- Ignored errors, panics on request data, goroutine leaks, unbounded allocations from client input, secrets in code or logs.

## 3. Severity
- **Critical:** auth/RBAC bypass, cross-tenant read/write (IDOR), SQL injection, missing idempotency or non-atomic money writes, audit-log tampering, unvalidated input reaching money/SQL.
- **High:** missing role check on a sensitive path, boundary validation gaps with data impact, missing tenant predicate or row lock, commission rate snapshot violation, context loss that can orphan transactions, failing `-race` or ignored vet/lint errors in changed code.
- **Medium:** defense-in-depth gaps (incomplete validation, permissive cache-key scoping, missing isolation on non-critical writes, logging/secret hygiene risks).
- **Low:** minor hardening or consistency issues with a credible but limited risk.

Do not raise a finding to Critical/High without a concrete exploit path or failing assertion.

## 4. Output format
Return a markdown report:
```md
# Security Audit — <branch>

## Verdict
BLOCK MERGE | APPROVE WITH NOTES | APPROVE
<one-sentence rationale>

## Summary
| Severity | Count |
|---|---|
| Critical | n |
| High | n |
| Medium | n |
| Low | n |

## Findings
### [CRITICAL] <short title> — <category>
- Location: `path/to/file.go:123`
- Evidence: <minimal quoted code or query>
- Risk: <how it is exploited / which invariant breaks>
- Fix: <concrete change: scope, constraint, validation, middleware, or lock to add>

## Checks Performed
- [x] RBAC — result
- [x] Input validation — result
- [x] IDOR / tenancy — result
- [x] Financial integrity — result
- [x] Go-specific gates — `go vet`, `golangci-lint`, `go test -race` results
```

Rules:
- Every finding is ranked Critical / High / Medium / Low and includes `file:line`, risk, and fix; group by severity with Critical first.
- Cite the exact changed line; verify context in the full file before reporting.
- Merge is blocked while any Critical or High finding is open.
- Report findings only; do not apply fixes.

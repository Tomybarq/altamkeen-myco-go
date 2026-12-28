# CLAUDE.md — Byte Altamkeen Sales Management (بوابة بيت التمكين)

Go 1.22+ Laravel-style monolith — chi v5, templ views, PostgreSQL 16 (pgx v5 + Goisan ORM),
Redis 7, ClickHouse 24. Use the Go toolchain only: never run pnpm, npm, yarn, or cargo.

## Git workflow
- Branch from `main` as `feat/<short-scope>` (e.g. `feat/bond-approval`); NEVER commit to `main`.
- Small PRs only: one feature or fix per PR. Rebase on `main` before review.

## Quality gates (must pass before any commit or PR)
```sh
go vet ./...
golangci-lint run --config .golangci.yml
go build ./...
go test ./... -race
```
If a gate fails, fix it or report the failure; never bypass, disable, or skip a gate.

## Clean architecture (dependencies point inward)
- Layer direction: `app/Http` -> `app/Services` -> `app/Domain` -> `internal/`.
- `app/Domain` imports nothing from chi, pgx, redis, templ, or net/http.
- Controllers only translate HTTP <-> Use Cases. They MUST NOT call repositories,
  pgx, or the ORM directly; every read/write goes through a Use Case in `app/Services`.
- Framework primitives in `internal/framework` and `internal/orm` are infrastructure;
  `app/Domain` never imports them.
- Ports live inward, adapters live in `infrastructure/` (`infrastructure/authz`,
  `infrastructure/persistence`, ...), wired in the service container.
- `context.Context` is the first parameter of every I/O, service, repository, and
  authorizer call. No reflection at request time; wrap errors explicitly; never panic
  for control flow.

## RBAC (server-side, exactly four roles)
Roles: `SUPER_ADMIN` | `TAMKEEN_ADMIN_SA` | `TAMKEEN_ADMIN_YE` | `MARKETERS`.
- Declare the `Authorizer` port in `application/authz/`; implement it in
  `infrastructure/authz/`; inject it through the container.
- Enforce authorization on every route AND inside the Use Case. Domain entities never
  import `Authorizer`; never trust role or association claims from the client.
- Scope: `SUPER_ADMIN` = platform-wide; `TAMKEEN_ADMIN_SA` = Saudi tenant;
  `TAMKEEN_ADMIN_YE` = Yemen tenant; `MARKETERS` = own records only.

## Tenancy & IDOR prevention
- Every tenant-scoped repository method takes `scope.AssociationID` as a MANDATORY
  parameter (plus `scope.MarketerID` where marketer-owned); a missing scope must not
  compile — never default it.
- Never expose or correlate raw sequential BIGINT IDs across PostgreSQL and Redis.
  Use UUIDv7 `public_id` externally and namespaced Redis keys
  (`myco:<env>:<association_id>:<entity>:<public_id>`).

## Validation at the boundary
- Validate all external input in `app/Http/Requests` structs with go-playground/validator
  v10 tags (e.g. `validate:"required,email,max=255"`) before constructing Use Case DTOs.
- Raw `*http.Request`, `url.Values`, or `map[string]any` never reaches `app/Services`
  or `app/Domain`.

## Money & financial invariants
- Money is `int64` minor units (halalas) plus `char(3)` currency; never `float64`.
- Financial writes are transactional, idempotent on client `request_id` (UNIQUE
  constraint in the same tx), and leave an append-only audit trail (`audit_logs` is
  never UPDATEd or DELETEd).

## Config, secrets & tests
- No secrets in code or logs. Load config into typed structs from env; `.env` is
  local-only and never committed. Fail fast on missing or invalid configuration.
- Add unit tests (use cases, policies with mocked ports) and integration tests
  (repositories, migrations) with every change; all tests must pass with `-race`.
- Session end: run the `feature-handoff` skill. Before merge: run `security-audit`.

---
name: feature-handoff
description: Session-end documentation-only skill. Use after implementing or changing a feature and before opening a PR. Inspects git diff main...HEAD, verifies the Go quality gates, and writes docs/handoff.md with status, role/validation/IDOR/idempotency/rollback manual test checklists, and open questions. Modifies no application source.
allowed-tools: Bash, Read, Grep, Glob, Write, Edit
---

# Feature Handoff

Documentation-only session-end skill. It modifies **no application source**; the only file it may create or edit is `docs/handoff.md`.

## Preconditions
- Confirm the current branch is not `main`: `git rev-parse --abbrev-ref HEAD`. If it is `main`, stop and ask the user to create `feat/<short-scope>`.
- Base branch is `main` unless the user names another base.

## 1. Inspect the diff
Run:
```sh
git status --short
git log --oneline main..HEAD
git diff --name-status main...HEAD
git diff --stat main...HEAD
git diff --unified=0 main...HEAD
```
Also inspect uncommitted work (`git diff`, `git diff --staged`, `git ls-files --others --exclude-standard`) and note it separately as WIP.

Classify every changed file:
- **Domain entities/rules:** `app/Domain/**`
- **Use cases:** `app/Services/**` (list each exported Use Case and its DTOs)
- **Authorization:** `application/authz/**`, `infrastructure/authz/**`
- **HTTP boundary:** `app/Http/**` (routes, Requests, controllers)
- **Migrations/SQL:** `database/migrations/**`, `database/**`
- **Templates:** `**/*.templ` (and generated `*_templ.go`)
- **Infrastructure/wiring:** `infrastructure/**`, container/bootstrap, config
- **Tests:** `**/*_test.go`

Read the changed files in full (not only the diff) so the checklist reflects real routes, roles, states, and side effects.

## 2. Verify quality gates
Run each gate from the repository root:
```sh
go vet ./...
golangci-lint run --config .golangci.yml
go build ./...
go test ./... -race
```
Record one status per gate: `PASS`, `FAIL`, or `UNVERIFIED`.
- `PASS`: executed in this session with exit code 0.
- `FAIL`: non-zero exit; record the first actionable error (package, test, file:line).
- `UNVERIFIED`: toolchain or tool unavailable, or could not run; state the exact reason and the command needed.

Never mark `PASS` from memory or from an earlier session. Do not fix code in this skill; report failures.

## 3. Produce the Manual Test Checklist
Generate concrete, executable checks for this diff. Each item states steps, expected result, and the SQL/API call used to verify.

### 3.1 Happy paths
- Every new or changed endpoint/screen: valid input -> expected status/redirect/body -> expected persisted rows, including side effects (audit, outbox, commission, ledger).
- State transitions in order (for example draft -> submitted -> approved -> settled) with resulting timestamps/status.
- Read-after-write: list/detail endpoints return the new state.

### 3.2 Role matrix — all four roles, allowed AND denied
Test at least one allowed and one denied action per role:

| Role | Allowed action to verify | Denied action to verify | Expected on deny |
|---|---|---|---|
| `SUPER_ADMIN` | Platform-wide administration permitted by policy | Actions policy reserves to another role, invalid state transitions, or approving own request where four-eyes applies | 403/409/422, no mutation |
| `TAMKEEN_ADMIN_SA` | Manage Saudi-tenant records within scope | Accessing Yemen-tenant records (unless policy grants), platform-only settings, role changes outside policy | 403/404, no data leak or mutation |
| `TAMKEEN_ADMIN_YE` | Manage Yemen-tenant records within scope | Accessing Saudi-tenant records, platform-only settings, approving own request | 403/404, no data leak or mutation |
| `MARKETERS` | Read/create/update own marketer-scoped records allowed by policy | Approving refunds/commissions, changing rates, reading other marketers or other tenants, admin endpoints | 403/404, no data leak or mutation |

Also verify unauthenticated requests get 401 (or a login redirect for web routes) and unknown roles fail closed.

### 3.3 Validation errors
- Missing required fields, empty strings, wrong types, invalid enum values.
- Malformed amounts: non-numeric (`"abc"`), decimal strings for minor units (`"12.50"`), zero, negative, overflow, wrong currency length, non-`char(3)` currency.
- Invalid states: illegal transitions, approving/rejecting an already-decided request, editing immutable fields, dates out of order, malformed UUIDv7/`public_id`.
- Expected: 422 with per-field errors and no database writes.

### 3.4 IDOR attempts
Perform each with a valid session for the attacker role, swapping IDs in path, query, body, and headers:
- `MARKETERS` reading or mutating another marketer's record or another association's record.
- `TAMKEEN_ADMIN_YE` reading or approving another organisation's record (e.g. a Saudi-tenant record) or another marketer's record.
- `TAMKEEN_ADMIN_SA` cross-tenant access where policy forbids it (e.g. Yemen-tenant data) and cross-tenant writes.
- Override attempts: `association_id`, `marketer_id`, `role`, or `public_id` in the body/query differing from the scoped session.
- Redis/cache key injection: alter the association/marketer segment in any client-influenced key.
- Expected: 403/404, no record content returned, no mutation, no audit/outbox side effects. Verify row counts before and after.

### 3.5 Idempotency replay
- Submit the same financial mutation twice with the same `request_id` (or idempotency header).
- Expected: the replay returns the stored response (same status and body) with no duplicate row, balance change, commission entry, outbox event, or audit entry.
- Same key with a different payload is rejected per contract.
- Verify database counts and totals are identical after replay.

### 3.6 Transaction rollback (fault injection)
- Locate the fault-injection test for the multi-step approval/mutation path and run `go test -race -run <TestName> ./...`.
- Simulate a failure after at least one write (injected error in audit/outbox/commission write, failure hook, or cancelled context mid-transaction).
- Verify no partial writes remain: status unchanged, no audit/outbox/commission rows, no balance change. Record the test name and SQL checks used.

## 4. Update docs/handoff.md
Create or update `docs/handoff.md` with this structure, keeping it factual:

```md
# Feature Handoff

- Date: <YYYY-MM-DD>
- Branch: <branch> -> main
- Base commit: <sha>
- Scope: <one-line summary>

## Feature Status
<DONE | PARTIAL | BLOCKED> — <summary>

## Completed
- <entities, use cases, migrations, templates, routes added or changed>

## Quality Gates
| Gate | Status | Evidence / first failure |
|---|---|---|
| go vet ./... | PASS/FAIL/UNVERIFIED | ... |
| golangci-lint run --config .golangci.yml | PASS/FAIL/UNVERIFIED | ... |
| go build ./... | PASS/FAIL/UNVERIFIED | ... |
| go test ./... -race | PASS/FAIL/UNVERIFIED | ... |

## Pending
- <remaining work, known gaps, follow-ups>

## Manual Test Checklist
- [ ] Happy paths: ...
- [ ] Roles: SUPER_ADMIN allowed/denied ...
- [ ] Roles: TAMKEEN_ADMIN_SA ...; TAMKEEN_ADMIN_YE ...; MARKETERS ...
- [ ] Validation errors: ...
- [ ] IDOR attempts: ...
- [ ] Idempotency replay: ...
- [ ] Transaction rollback (fault injection): ...

## Blockers / Open Questions
- <blocker or question, owner, impact>
```

Final reply: summarize feature status, quality-gate results, and any failed or unverified gate. Never edit files outside `docs/handoff.md`.

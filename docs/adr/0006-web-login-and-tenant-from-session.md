# ADR-0006: Web login and tenant from the session

- Status: accepted (Section 8)
- Date: 2026-12-29
- Design: v1 is frozen; this ADR adds PG migration 0017 and no change to 0001-0016.

## Context

The preview pages (dashboards, bond list/show/issue/pay) took the association
id from the URL and carried no authentication, so `openApp` refused to mount
them when `APP_ENV=production`. The frozen schema already holds everything a
login needs: `users` (argon2id `password_hash`, `scope`, `role`,
`association_id`, `last_login_at`), the `auth_find_user()` SECURITY DEFINER
function (0004), `audit_logs` (0012) and fail-closed RLS (0015). Email is
unique per association, not globally, so a login must name its association.

## Decision

1. **Login form** (`GET/POST /login`, `POST /logout`, package
   `app/http/session`): association code (`AS001`, empty for a Bayt
   Al-Tamkeen operator), email, password. CSRF-checked like every form.
2. **Migration PG 0017 `auth_find_association(code)`**: associations is
   invisible to `app_rw` before a tenant is set, so the code is resolved by a
   SECURITY DEFINER function owned by `app_migrator`, the same pattern as
   `auth_find_user()`. It only returns `onboarding`/`active`, non-deleted
   associations, so a suspended association can no longer sign in.
3. **Sessions**: opaque 256-bit id in Redis (`<prefix>sess:<id>`, 24 h sliding),
   cookie `myco_session` HttpOnly, SameSite=Lax, Secure from
   `config.App.CookieSecure` (true everywhere except `APP_ENV=local`). A new id
   is issued on every login (no fixation); logout deletes it.
4. **Tenant from the session**: routes keep their `/associations/{id}/...`
   shape, but `auth.RequireAssociation` compares the URL id with the
   session's association. Another association's id answers **404** (neither
   confirmed nor denied). The handlers then run `TenantTx` with that id, and
   RLS stays the second line of defence.
5. **Roles** (frozen `users_role_ck`):
   - platform (`super_admin`, `platform_admin`, `platform_staff`): every
     dashboard, read-only on association pages (403 on POST). Operator writes
     must go through the audited `app_platform` pool, not these routes.
   - `assoc_owner`, `assoc_admin`, `assoc_staff`: their own association,
     read and write.
   - `assoc_viewer`: their own association, read-only.
6. **Brute force**: Redis token bucket on `POST /login`, 5 attempts then one
   every 12 s per IP+email (`middleware.LoginKey`). Every failure returns the
   same message, and unknown emails or codes still run one argon2id check
   (`auth.BurnPasswordCheck`) so timing does not reveal accounts.
7. **Audit**: `auth.login.succeeded`, `auth.login.failed` and `auth.logout`
   go to `audit_logs` (`subject_type = 'user'`, `changes = {"reason": ...}`,
   never the email or password) inside the association's `TenantTx`; a
   success also stamps `users.last_login_at`. Operator events need the
   optional `PLATFORM_DSN` (`app_platform`) pool because `app_rw` cannot
   write a row without an association; without it they go to the structured
   log. A login with an unknown association code has no tenant, so it is
   logged, not audited. An audit write failure is logged and never blocks
   the user.
8. **Mounting**: application pages are mounted in every environment,
   production included, but only when Postgres (`OLTP_DSN`) and Redis are
   reachable; otherwise only the public pages exist.

## Consequences

- The production gate in `openApp` is gone: there is no unauthenticated
  application page left.
- Platform operators cannot issue or pay bonds from the association pages
  until an audited operator flow on `app_platform` exists.
- Sessions of a suspended association live until they expire (24 h) or are
  deleted; suspension blocks new logins at once.
- `remoteIP` records the TCP peer; behind a load balancer the proxy must
  pass the real client address before the audit IP is meaningful. The rate
  limiter already reads `X-Forwarded-For`, so the edge proxy must overwrite
  it.

## Open (needs a decision)

- **Marketer logins**: `marketers` (0007) are not `users`, and
  `users_role_ck` has no marketer role, so "a marketer sees only own bonds"
  needs a new migration (a `users.marketer_id` link plus an
  `assoc_marketer` role, or a separate link table) and a filter on
  `donation_bonds.marketer_id`. Not built until that is decided.
- No user-management command yet (create user, reset password); MFA
  (`users.mfa_enabled`) and email verification are not enforced yet.

# WMP Backend Audit Report (Day 2 — Phase 1)

**Scope:** Read-only audit of `wmp/` against `Software Requirements Specification.docx` (SRS-WMP-001 v0.2) and the approved Go stack.

> **SRS Conflict Note (Per Working Agreement):** In `Software Requirements Specification.docx`, the metadata table (page 1) specifies `Technology: Go (server), PostgreSQL (database)`, whereas Sections `2.2`, `2.5`, `2.6`, `5 (NFR-MNT-01)`, and `6.1` specify `Node.js` and `TypeScript`. Proceeded under the approved Go deviation (to be recorded in `docs/adr/0001-use-go-backend.md` in Phase 2).

---

## Critical Findings

### C-01: Hardcoded database fallback DSN with embedded secret and wrong port (`5432`)
- **Location:** `cmd/api/main.go:14-17`
- **Why it matters:** Falls back to `"postgres://wmp:secret@localhost:5432/wmp"` when `DATABASE_URL` is unset. This embeds credentials in source control, fails silently into a wrong local instance (Windows uses `5432`), and violates fail-fast configuration.
- **SRS Reference:** `NFR-SEC-07` (secrets from env/secret manager, never source control); Fixed Stack (`5433:5432`).
- **Proposed Fix:** Add `internal/config` that reads `DATABASE_URL` and `JWT_SECRET` from env, fails fast if missing, and provide `.env.example`.

### C-02: Authentication, Email OTP, JWT sessions, and RBAC completely unimplemented
- **Location:** `internal/auth/auth.go:1` (empty stub)
- **Why it matters:** No user registration, password hashing (`bcrypt` cost >= 12), email OTP verification, login, JWT access tokens (15m), rotating refresh tokens (7d `httpOnly`, `Secure`, `SameSite` cookies), or `/api/v1/me` exist.
- **SRS Reference:** `FR-AUTH-01` to `FR-AUTH-07`, `FR-RBAC-04` (deny by default).
- **Proposed Fix:** Implement `auth` module (`handler -> service -> store`) with `bcrypt` (>=12), `golang-jwt/jwt/v5`, `crypto/rand` hashed OTPs, and auth middleware.

### C-03: Missing account lockout, rate limiting, and neutral error handling
- **Location:** `internal/auth/auth.go:1`, `cmd/api/main.go:24-36`
- **Why it matters:** Without 5-failure/15-minute lockout, per-IP/per-email rate limiting, and neutral `/register` & `/resend-otp` & `/login` responses, attackers can brute-force accounts and enumerate registered emails.
- **SRS Reference:** `FR-AUTH-05`, `NFR-SEC-05`.
- **Proposed Fix:** Add per-IP/per-email rate limiting middleware, `failed_login_count` + `locked_until` lockout enforcement, and neutral responses.

### C-04: Hardcoded PostgreSQL password and conflicting port `5432` in `docker-compose.yml`
- **Location:** `docker-compose.yml:6,9`
- **Why it matters:** `POSTGRES_PASSWORD: simba-tech` is hardcoded in committed YAML and host port `5432:5432` conflicts with Windows' local PostgreSQL service.
- **SRS Reference:** `NFR-SEC-07`, Fixed Stack (`5433:5432`).
- **Proposed Fix:** Map `"5433:5432"`, parameterize credentials via `.env` / env vars with dev defaults only if documented, and add `mailpit` + healthchecks.

---

## High Findings

### H-01: Missing `audit_log` table and audit recording package
- **Location:** `migrations/001_init.up.sql:1-43` (absent), `internal/` (absent)
- **Why it matters:** Auth events (register, login, failed login, lockout, logout, refresh reuse) and data mutations have no append-only audit trail.
- **SRS Reference:** `BR-08`, `FR-AUD-01`, `FR-AUD-02`, SRS `7.2`.
- **Proposed Fix:** Add `audit_log` table in a new migration (`up`/`down`) and an `internal/audit` package recording user, org, IP, channel, action, and timestamp.

### H-02: Missing `otp_codes` and `refresh_tokens` tables, plus auth columns on `users`
- **Location:** `migrations/001_init.up.sql:8-18`
- **Why it matters:** `users` lacks `email_verified_at`, `failed_login_count`, `locked_until`; there are no `otp_codes` or `refresh_tokens` tables to store hashed OTPs, attempt counts, or refresh token families for reuse detection.
- **SRS Reference:** `FR-AUTH-05`, `FR-AUTH-06`, Phase 3 Data Model.
- **Proposed Fix:** Create `002_*.up.sql` / `.down.sql` adding those columns/tables with `org_id` and lookup indexes.

### H-03: HTTP `Content-Type` header set after `WriteHeader(503)` on `/health`
- **Location:** `cmd/api/main.go:29-31`
- **Why it matters:** Calling `w.Header().Set("Content-Type", "application/json")` on line 31 after `w.WriteHeader(http.StatusServiceUnavailable)` on line 29 has no effect in `net/http`; degraded health responses go out with the wrong content type.
- **SRS Reference:** SRS `8.1` (JSON responses).
- **Proposed Fix:** Set `Content-Type` header before `WriteHeader` via a shared JSON response helper.

### H-04: No request body size limits, panic recovery, or security headers
- **Location:** `cmd/api/main.go:24-36`
- **Why it matters:** Unbounded request bodies enable memory exhaustion; panics in handlers crash the whole server; missing `X-Content-Type-Options`, `X-Frame-Options`, and CSP headers violate baseline OWASP hardening.
- **SRS Reference:** `NFR-SEC-01`, `NFR-SEC-04`.
- **Proposed Fix:** Add middleware for `http.MaxBytesReader`, panic recovery returning `500` SRS error JSON, and OWASP security headers.

### H-05: Missing HTTP server timeouts and graceful shutdown
- **Location:** `cmd/api/main.go:36`
- **Why it matters:** `http.ListenAndServe` has infinite read/write timeouts (slowloris risk) and kills in-flight requests and `pgxpool` connections abruptly on process stop.
- **SRS Reference:** `NFR-REL-01`, Operations standard.
- **Proposed Fix:** Construct an explicit `http.Server` with `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`, and `signal.NotifyContext` + `srv.Shutdown`.

### H-06: Missing `.down.sql` rollback migration for `001_init`
- **Location:** `migrations/001_init.up.sql:1-43`
- **Why it matters:** Cannot roll back schema changes cleanly with `golang-migrate`.
- **SRS Reference:** `NFR-MNT-04` ("Database changes shall be versioned migrations that can be rolled back").
- **Proposed Fix:** Add `migrations/001_init.down.sql` and `scripts/migrate.ps1`.

---

## Medium Findings

### M-01: `team_members` lacks `org_id` and reverse lookup index
- **Location:** `migrations/001_init.up.sql:28-32`
- **Why it matters:** Join table omits `org_id` (required for multi-tenant isolation) and has `PRIMARY KEY (team_id, user_id)` with no index on `(user_id)` for looking up a user's teams.
- **SRS Reference:** `BR-01`, SRS `6.3` (`org_id` on every table), `NFR-PERF-01`.
- **Proposed Fix:** Add `org_id` (or enforce via composite FK / column) and create `team_members_user_idx` in Phase 2/Phase 1 migrations.

### M-02: Missing `CHECK` constraints on `users.status` and `projects.status`, and missing FK indexes
- **Location:** `migrations/001_init.up.sql:14,40`
- **Why it matters:** Arbitrary strings can be inserted into `status` columns; missing indexes on `users(org_id)`, `users(manager_id)`, `teams(org_id)`, `projects(org_id)`, `projects(owner_id)` degrade query performance as data grows.
- **SRS Reference:** `FR-ORG-08`, `FR-PRJ-01`, `NFR-DAT-01`, `NFR-SCAL-01`.
- **Proposed Fix:** Add `CHECK` constraints and indexes in migration `002`.

### M-03: Ignored error on `json.NewEncoder(w).Encode(...)` and un-timed `pool.Ping`
- **Location:** `cmd/api/main.go:27,32`
- **Why it matters:** Encoding errors are silently discarded; `pool.Ping(r.Context())` has no upper-bound timeout if the client has no deadline.
- **SRS Reference:** Engineering Standards ("No ignored errors"), `NFR-PERF-01`.
- **Proposed Fix:** Wrap `pool.Ping` with a 2s `context.WithTimeout` and handle `Encode` errors.

### M-04: Plain unstructured logging without request IDs; `/health` and `/ready` not separated
- **Location:** `cmd/api/main.go:20,25,35-36`
- **Why it matters:** `log.Println` produces unstructured text without correlation IDs; container orchestrators need `/health` (liveness) distinct from `/ready` (DB readiness).
- **SRS Reference:** `NFR-OBS-01`, `NFR-OBS-02`.
- **Proposed Fix:** Use `log/slog` JSON handler with request ID context middleware and split `/health` and `/ready`.

### M-05: Missing layering (`handler -> service -> store`) and `route.go`
- **Location:** `cmd/api/main.go:13-37`, `internal/helpers/` (empty)
- **Why it matters:** SQL/DB pool and HTTP handler live in `main()`; business logic cannot be unit-tested without HTTP or DB.
- **SRS Reference:** SRS `6.1`, `6.2`, Engineering Standards.
- **Proposed Fix:** Organize `internal/<module>` into `handler`, `service`, `store`, and centralize route registration in `cmd/api/route.go`.

### M-06: No OpenAPI/Swagger documentation or `docs/adr/`
- **Location:** Repository root (`wmp/`)
- **Why it matters:** API endpoints are undocumented and the approved Go deviation from Node.js is unrecorded.
- **SRS Reference:** `FR-API-01`, `NFR-MNT-03`, `NFR-MNT-05`.
- **Proposed Fix:** Add Swagger (`swaggo/swag` + `http-swagger`), `docs/openapi.yaml`, `README.md`, and `docs/adr/0001-use-go-backend.md`.

---

## Low Findings

### L-01: `pgx/v5` marked `// indirect` in `go.mod`
- **Location:** `go.mod:8`
- **Why it matters:** Direct dependency `github.com/jackc/pgx/v5` is listed as `indirect`; `go mod tidy` has not been run since adding `cmd/api/main.go`.
- **SRS Reference:** `NFR-MNT-01` / Go hygiene.
- **Proposed Fix:** Run `go mod tidy` when adding Phase 2/3 dependencies.

### L-02: Missing `mailpit` and `db` healthcheck in `docker-compose.yml`
- **Location:** `docker-compose.yml:1-13`
- **Why it matters:** Local email OTP testing has no SMTP sink/UI, and dependent services/scripts cannot wait on DB readiness.
- **SRS Reference:** Fixed Stack (Mailpit on port `8025`).
- **Proposed Fix:** Add `mailpit` (`1025`, `8025`) and `pg_isready` healthcheck in Phase 2.

### L-03: Explicit `pgcrypto` extension missing from `001_init.up.sql`
- **Location:** `migrations/001_init.up.sql:1-2`
- **Why it matters:** SRS `7.2` explicitly initializes `CREATE EXTENSION IF NOT EXISTS pgcrypto;` before `gen_random_uuid()`.
- **SRS Reference:** SRS `7.2`.
- **Proposed Fix:** Add `CREATE EXTENSION IF NOT EXISTS pgcrypto;` in `002`.

# OWASP ASVS Level 2 Basics — Security Review (M10)

Reviewed scope: `wmp/cmd/api`, `wmp/cmd/worker`, `wmp/internal/*`, `wmp/Dockerfile`, `wmp/docker-compose.prod.yml`, `wmp/Caddyfile`.

## 1. Automated Scan Summary (`govulncheck`)

Initial `govulncheck ./...` run against `go1.27.3` + `golang.org/x/net@v0.62.0` detected:
- **`GO-2026-7052` & `GO-2026-7051`** in `golang.org/x/net@v0.62.0` (fixed in `v0.64.0`)
- **7 Go stdlib issues** (`GO-2026-7052`, `7051`, `7049`, `7039`, `7038`, `7037`, `6859`) in `go1.27.3` (fixed in `go1.27.5`)

Remediation applied in M10:
- Upgraded `golang.org/x/net` to `v0.64.0` (and `golang.org/x/crypto` to `v0.60.0`) in `go.mod` / `go.sum`.
- `Dockerfile` uses `golang:1.27-alpine` and `.github/workflows/ci.yml` uses `go-version: "1.27.x"` so CI and production containers build with Go `1.27.5+`.
- **Action item for local Windows dev machine:** upgrade local Go toolchain from `1.27.3` to `1.27.5+` when convenient.

## 2. ASVS Control Checklist & Findings

| Area | Control | Status | Findings & Fix Applied |
|---|---|---|---|
| **V2 Auth & OTP** | bcrypt >= 12, 10–72 byte password policy, `crypto/rand` SHA-256 OTP (`<= 5` attempts, 10m TTL, 60s resend cooldown), 5-failure account lockout | **Pass** | Verified by `internal/auth` unit + PostgreSQL integration tests. |
| **V3 Session / Tokens** | 15m JWT access token, 7d rotating `httpOnly` + `SameSite` + `CookieSecure` refresh cookie, family revocation on reuse, fail-fast `JWT_SECRET >= 32` chars | **Pass** | Secrets also loadable from `<KEY>_FILE` in `internal/config/config.go`. |
| **V4 Access Control** | Deny-by-default `rbac.Service.Can`, `org_id`/`user_id` exclusively from verified JWT, cross-org returns `404` (existence hidden), prepared AI guard (`internal/aiguard`) | **Pass** | `TestRBACIntegrationAllRolesPermissionsAndCrossOrgIsolation` & `TestAuthorizeAIQueryAndSanitizePayloadTableDriven`. |
| **V11 / DoS Rate Limits** | Route-group rate limiting | **Fixed (High)** | Previously only auth (`20/min`) and OTP (`10/min`) routes had rate limiters. Added general `/api/v1/*` limiter (`120/min` per IP, keeping `/health` & `/ready` unthrottled) and strict `10/min` limiter on `POST /api/v1/imports` in `cmd/api/route.go`, tested in `TestRouteGroupRateLimitsAndHealthExemption`. |
| **V13 Body Limits** | Bounded request sizes | **Pass** | Global `1 MiB` JSON limit (`helpers.BodyLimit` + `helpers.DecodeJSON`), `11 MiB` cap exclusively on `POST /api/v1/imports`, and `10 MiB` (`MaxImportFileBytes`) parse limit in `imports.Handler.Upload`. |
| **V14 HTTP Security Headers & CORS** | Baseline headers, strict CSP, HSTS in prod, explicit CORS origins | **Pass** | Fixed `helpers.CORS` so `*` never emits `Access-Control-Allow-Credentials: true`, and `config.LoadFromEnv()` rejects `*` or empty `CORS_ORIGINS` in `APP_ENV=production`. |
| **V7 Error Leakage** | SRS 8.1 `{"code","status","title"}`, zero SQL/stack leakage | **Fixed (Medium)** | All handlers return generic `INTERNAL_ERROR` on 500s; hardened `helpers.DecodeJSON` default branch in `internal/helpers/http.go` so unexpected I/O errors return `"invalid JSON request body"` instead of raw internal strings. |
| **Deployment Topology** | Non-root container, TLS termination, DB isolated | **Pass** | `Dockerfile` runs as `wmp:wmp` (UID 10001); `docker-compose.prod.yml` publishes only Caddy `80/443`, keeps PostgreSQL 18 on private `wmp_internal` network without host ports, and disables Swagger UI by default in production. |

## 3. Residual Low/Operational Notes

- `helpers.ClientIP` reads `X-Forwarded-For` / `X-Real-IP`. In production (`docker-compose.prod.yml`), `api:8080` is reachable **only** from Caddy on the private Docker network, and Caddy overwrites untrusted client `X-Forwarded-For` headers by default.
- In-memory token-bucket rate limiters assume single-replica `api`. If horizontally scaled behind multiple `api` replicas in future phases, move rate limiting to Redis or Caddy.

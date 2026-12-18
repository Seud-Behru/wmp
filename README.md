# Work Management Platform (WMP) — Backend

Go 1.27 + PostgreSQL 18 modular-monolith REST API for **Simbatech Trading PLC** (`SRS-WMP-001`).

## Prerequisites

- **Go 1.27+** (Go `1.27.5+` recommended for stdlib security fixes; Docker/CI builds with latest `1.27`)
- **Docker & Docker Compose** (PostgreSQL 18 on host port `5433`, Mailpit on `1025`/`8025`)
- **PowerShell 5.1+** (Windows) or **Bash** (Linux/macOS)

## Local Setup & Run

1. Start PostgreSQL 18 and Mailpit:
   ```powershell
   docker compose up -d
   ```
2. Copy `.env.example` to `.env` and set a strong `JWT_SECRET` (at least 32 characters):
   ```powershell
   Copy-Item .env.example .env
   ```
3. Run database migrations:
   ```powershell
   .\scripts\migrate.ps1 -Direction up     # Windows
   ./scripts/migrate.sh up                  # Linux / macOS
   ```
4. Seed RBAC roles (optional for manual testing; first registered org user becomes `OWNER`):
   ```powershell
   .\scripts\seed.ps1                       # or: go run ./cmd/seed
   ```
5. Start the API server (embedded outbox worker by default):
   ```powershell
   go run ./cmd/api
   ```

To run the background worker separately (matching production):
```powershell
$env:WORKER_MODE = "external"; go run ./cmd/api
# In a second terminal:
go run ./cmd/worker
```

### Optional Telegram notifications

Set `TELEGRAM_BOT_TOKEN`, `TELEGRAM_BOT_USERNAME` (without `@`), and a random
`TELEGRAM_WEBHOOK_SECRET` of at least 32 URL-safe characters. Configure the bot
webhook as described in [docs/runbook.md](docs/runbook.md), run migrations, and
restart both API and worker. Users then create a short-lived link in
`POST /api/v1/me/telegram/link`, open it in a private chat with the bot, and
enable Telegram per event in their notification preferences. `DELETE
/api/v1/me/telegram` unlinks the chat and disables Telegram preferences.

## Testing & Security Checks

Integration tests run automatically against live PostgreSQL 18 (`127.0.0.1:5433`) and Mailpit (`127.0.0.1:1025`/`8025`):

```powershell
gofmt -l .
go vet ./...
go test -v -cover -count=1 ./...
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

On Linux/macOS (or Windows with `gcc` + `CGO_ENABLED=1`), include the race detector:
```bash
go test -v -race -cover -count=1 ./...
```

## Swagger & OpenAPI

- **Swagger UI:** `http://localhost:8080/swagger/index.html` (disabled automatically when `APP_ENV=production`)
- **OpenAPI JSON:** `http://localhost:8080/api/v1/openapi.json`
- **OpenAPI YAML:** `http://localhost:8080/api/v1/openapi.yaml` (mirrored at [docs/openapi.yaml](docs/openapi.yaml))
- **Mailpit Web UI:** `http://localhost:8025`

Regenerate OpenAPI files after handler annotation edits:
```powershell
swag init -g cmd/api/main.go -o cmd/api/docs --parseInternal
Copy-Item cmd/api/docs/swagger.yaml docs/openapi.yaml
```

## Production Deployment

- **Self-hosted Docker + Caddy TLS:** see **[docs/runbook.md](docs/runbook.md)** and **[docs/backup-restore.md](docs/backup-restore.md)** (`Dockerfile`, `docker-compose.prod.yml`, `Caddyfile`).
- **GitHub Actions CI/CD:** **[.github/workflows/ci.yml](.github/workflows/ci.yml)** runs `gofmt`, `go vet`, `golangci-lint`, fail-on-skip `go test -race`, `govulncheck`, pushes to `ghcr.io/seud-behru/wmp`, and supports manual SSH deploys with automatic `/ready` rollback.
- **Render deployment:** see **[docs/render-deploy.md](docs/render-deploy.md)** (`MAIL_PROVIDER=brevo` + `MAIL_API_KEY` or `MAIL_PROVIDER=appsscript` + `APPS_SCRIPT_URL` + shared-token `MAIL_API_KEY` are HTTPS relay options on Render free tier).

## Documentation Map

- [docs/architecture.md](docs/architecture.md) — module architecture, `FR-AI-03` guard & outbox data flow
- [docs/runbook.md](docs/runbook.md) — start/stop, backups, secret rotation, log queries, incident response
- [docs/security-review-asvs.md](docs/security-review-asvs.md) — OWASP ASVS Level 2 review & `govulncheck` report
- [docs/progress.md](docs/progress.md) — SRS requirement & acceptance test (`AT-01`–`AT-24`) status matrix
- [docs/openapi.yaml](docs/openapi.yaml) — full `/api/v1` OpenAPI specification
- [docs/adr/](docs/adr/) — Architecture Decision Records (`0001`–`0003`)

## Example Auth Flow (PowerShell)

```powershell
$base = "http://localhost:8080/api/v1"

Invoke-RestMethod -Method Post -Uri "$base/auth/register" -ContentType "application/json" `
  -Body '{"email":"intern@simbatech.et","fullName":"Teferi Tesfaye","password":"StrongPassword#2026"}'

# Inspect the 6-digit OTP in Mailpit (http://localhost:8025), then verify:
Invoke-RestMethod -Method Post -Uri "$base/auth/verify-otp" -ContentType "application/json" `
  -Body '{"email":"intern@simbatech.et","code":"123456"}'

$login = Invoke-RestMethod -Method Post -Uri "$base/auth/login" -SessionVariable session -ContentType "application/json" `
  -Body '{"email":"intern@simbatech.et","password":"StrongPassword#2026"}'

Invoke-RestMethod -Method Get -Uri "$base/me" -Headers @{ Authorization = "Bearer $($login.accessToken)" }
```

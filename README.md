# Work Management Platform (WMP) — Backend

Go 1.27 + PostgreSQL 18 modular-monolith backend implementing **SRS-WMP-001**.

## Prerequisites

- Go 1.27+
- Docker (PostgreSQL 18 on host port `5433`, Mailpit on `1025`/`8025`)
- PowerShell (Windows) or Bash (Linux/macOS)

## Setup & Run (local)

1. Start PostgreSQL 18 and Mailpit:
   ```bash
   docker compose up -d
   ```
2. Create `.env` from `.env.example` and set a strong `JWT_SECRET` (32+ characters):
   ```bash
   cp .env.example .env
   ```
3. Run migrations:
   ```bash
   ./scripts/migrate.sh up          # Linux/macOS
   .\scripts\migrate.ps1 -Direction up   # Windows
   ```
4. Start the API (embedded worker by default):
   ```bash
   go run ./cmd/api
   ```

### Dedicated worker (optional)

```bash
WORKER_MODE=external go run ./cmd/api &
go run ./cmd/worker
```

## Swagger & OpenAPI

- **Swagger UI:** http://localhost:8080/swagger/index.html
- **OpenAPI JSON:** http://localhost:8080/api/v1/openapi.json
- **OpenAPI YAML:** http://localhost:8080/api/v1/openapi.yaml (also `docs/openapi.yaml`)
- **Mailpit:** http://localhost:8025

Regenerate after handler annotation changes:
```bash
swag init -g cmd/api/main.go -o cmd/api/docs --parseInternal
cp cmd/api/docs/swagger.yaml docs/openapi.yaml
```

## Tests

```bash
go vet ./...
go test -v -race -count=1 ./...
```

Integration tests run automatically when PostgreSQL is on `127.0.0.1:5433` (and Mailpit for auth email tests).

## Seed (RBAC roles)

```bash
.\scripts\seed.ps1   # or go run ./cmd/seed
```

## Production

See **[docs/runbook.md](docs/runbook.md)** and **[docs/architecture.md](docs/architecture.md)**.

Quick start:
```bash
# Set POSTGRES_PASSWORD, JWT_SECRET, APP_DOMAIN, CORS_ORIGINS, SMTP_* in .env
docker compose -f docker-compose.prod.yml up -d --build
DATABASE_URL=postgres://wmp:...@db:5432/wmp?sslmode=disable ./scripts/migrate.sh up
curl -fsS https://$APP_DOMAIN/ready
```

Images publish to `ghcr.io/seud-behru/wmp` via `.github/workflows/ci.yml`.

## Example auth flow (PowerShell)

```powershell
$base = "http://localhost:8080/api/v1"

Invoke-RestMethod -Method Post -Uri "$base/auth/register" -ContentType "application/json" -Body '{"email":"intern@simbatech.et","fullName":"Teferi Tesfaye","password":"StrongPassword#2026"}'

Invoke-RestMethod -Method Post -Uri "$base/auth/verify-otp" -ContentType "application/json" -Body '{"email":"intern@simbatech.et","code":"123456"}'

$login = Invoke-RestMethod -Method Post -Uri "$base/auth/login" -SessionVariable session -ContentType "application/json" -Body '{"email":"intern@simbatech.et","password":"StrongPassword#2026"}'

Invoke-RestMethod -Method Get -Uri "$base/me" -Headers @{ Authorization = "Bearer $($login.accessToken)" }
```

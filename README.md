# Work Management Platform (WMP) — Backend

Go 1.27 + PostgreSQL modular-monolith backend implementing **SRS-WMP-001**.

## Prerequisites

- Go 1.27+
- Docker (PostgreSQL on host port `5433`, Mailpit on `1025`/`8025`)
- PowerShell (Windows) or Bash (Linux/macOS)

## Setup & Run (local)

1. Start PostgreSQL and Mailpit:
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
   .\\scripts\\migrate.ps1 -Direction up   # Windows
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
.\\scripts\\seed.ps1   # or go run ./cmd/seed
```

## Email on Render (and other SMTP-blocked hosts)

Render's free plan blocks outbound SMTP (ports 25, 465, 587). Set:

```bash
MAIL_PROVIDER=brevo
MAIL_API_KEY=xkeysib-...          # from Brevo dashboard
MAIL_FROM_NAME=WMP
SMTP_FROM=no-reply@your-verified-domain.com
```

Local development keeps the default `MAIL_PROVIDER=smtp` against Mailpit.

## Deploy to Render

Full steps: **[docs/render-deploy.md](docs/render-deploy.md)**.

Short version:
1. Push `main` (includes `render.yaml`).
2. Render Dashboard → **New** → **Blueprint** → select this repo.
3. Set `CORS_ORIGINS` + `MAIL_PROVIDER=brevo` + `MAIL_API_KEY` + `SMTP_FROM` on **wmp-api**.
4. Check `https://<service>.onrender.com/health` and `/ready`.

## Production (self-hosted Docker)

See **[docs/runbook.md](docs/runbook.md)** and **[docs/architecture.md](docs/architecture.md)**.

```bash
docker compose -f docker-compose.prod.yml up -d --build
DATABASE_URL=postgres://wmp:...@db:5432/wmp?sslmode=disable ./scripts/migrate.sh up
curl -fsS https://$APP_DOMAIN/ready
```

Images can also publish to `ghcr.io/seud-behru/wmp` via `.github/workflows/ci.yml`.

## Example auth flow (PowerShell)

```powershell
$base = "http://localhost:8080/api/v1"

Invoke-RestMethod -Method Post -Uri "$base/auth/register" -ContentType "application/json" -Body '{"email":"intern@simbatech.et","fullName":"Teferi Tesfaye","password":"StrongPassword#2026"}'

Invoke-RestMethod -Method Post -Uri "$base/auth/verify-otp" -ContentType "application/json" -Body '{"email":"intern@simbatech.et","code":"123456"}'

$login = Invoke-RestMethod -Method Post -Uri "$base/auth/login" -SessionVariable session -ContentType "application/json" -Body '{"email":"intern@simbatech.et","password":"StrongPassword#2026"}'

Invoke-RestMethod -Method Get -Uri "$base/me" -Headers @{ Authorization = "Bearer $($login.accessToken)" }
```

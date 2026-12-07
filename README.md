# Work Management Platform (WMP) — Backend

Go 1.27 + PostgreSQL 18 modular-monolith backend implementing **SRS-WMP-001** (Foundations, Audit Logging, Swagger/OpenAPI, and Email OTP Authentication).

## Prerequisites

- Go 1.27+
- Docker Desktop (for PostgreSQL 18 on host port `5433` and Mailpit on `1025`/`8025`)
- Windows PowerShell

## Setup & Run (PowerShell)

1. Start PostgreSQL 18 and Mailpit:
   ```powershell
   docker compose up -d
   ```
2. Create `.env` from `.env.example` and set a strong `JWT_SECRET` (32+ characters):
   ```powershell
   Copy-Item .env.example .env
   ```
3. Run versioned SQL migrations (`up`):
   ```powershell
   .\scripts\migrate.ps1 -Direction up
   ```
4. Start the API server:
   ```powershell
   go run ./cmd/api
   ```

## Swagger & OpenAPI Documentation

- **Swagger UI:** `http://localhost:8080/swagger/index.html`
- **OpenAPI JSON:** `http://localhost:8080/api/v1/openapi.json`
- **OpenAPI YAML:** `http://localhost:8080/api/v1/openapi.yaml` (also saved in `docs/openapi.yaml`)
- **Mailpit Web UI (view OTP emails):** `http://localhost:8025`

To regenerate Swagger docs after editing handler annotations:
```powershell
swag init -g cmd/api/main.go -o cmd/api/docs --parseInternal
Copy-Item cmd/api/docs/swagger.yaml docs/openapi.yaml -Force
```

## Running Tests

```powershell
go vet ./...
go test -v -race -count=1 ./...
```
Note: `internal/audit`, `internal/auth`, and `internal/rbac` include PostgreSQL 18 + Mailpit integration tests that execute automatically when `127.0.0.1:5433` and `127.0.0.1:8025` are running.

## Local Development Seed (M1 RBAC)

Seeds the default organization and one `ACTIVE` user per SRS role (`OWNER`, `ADMIN`, `MANAGER`, `TEAM_LEAD`, `MEMBER`, `GUEST`, `VIEWER`):
```powershell
.\scripts\seed.ps1
```

## Example PowerShell Requests (Auth Flow)

```powershell
$base = "http://localhost:8080/api/v1"

# 1. Register (check http://localhost:8025 for the 6-digit OTP email)
Invoke-RestMethod -Method Post -Uri "$base/auth/register" -ContentType "application/json" -Body '{"email":"intern@simbatech.et","fullName":"Teferi Tesfaye","password":"StrongPassword#2026"}'

# 2. Resend OTP (enforces 60s cooldown)
Invoke-RestMethod -Method Post -Uri "$base/auth/resend-otp" -ContentType "application/json" -Body '{"email":"intern@simbatech.et"}'

# 3. Verify Email OTP (replace 123456 with the code from Mailpit)
Invoke-RestMethod -Method Post -Uri "$base/auth/verify-otp" -ContentType "application/json" -Body '{"email":"intern@simbatech.et","code":"123456"}'

# 4. Login (captures httpOnly cookies in $session and returns accessToken)
$login = Invoke-RestMethod -Method Post -Uri "$base/auth/login" -SessionVariable session -ContentType "application/json" -Body '{"email":"intern@simbatech.et","password":"StrongPassword#2026"}'

# 5. Get current user (/me)
Invoke-RestMethod -Method Get -Uri "$base/me" -Headers @{ Authorization = "Bearer $($login.accessToken)" }

# 6. Refresh tokens (uses rotated httpOnly cookie stored in $session)
$refreshed = Invoke-RestMethod -Method Post -Uri "$base/auth/refresh" -WebSession $session

# 7. Forgot & Reset Password (check Mailpit for 30-min RESET_PASSWORD OTP)
Invoke-RestMethod -Method Post -Uri "$base/auth/forgot-password" -ContentType "application/json" -Body '{"email":"intern@simbatech.et"}'
Invoke-RestMethod -Method Post -Uri "$base/auth/reset-password" -ContentType "application/json" -Body '{"email":"intern@simbatech.et","code":"654321","newPassword":"NewStrongPassword#2026"}'

# 8. Logout
Invoke-RestMethod -Method Post -Uri "$base/auth/logout" -WebSession $session
```

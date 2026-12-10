# WMP Operations Runbook

## Local development

```bash
docker compose up -d          # postgres:18 on :5433, Mailpit on :1025/:8025
cp .env.example .env          # set JWT_SECRET (32+ chars)
./scripts/migrate.sh up
go run ./cmd/api              # WORKER_MODE=embedded by default
```

Windows: use `scripts/migrate.ps1` and PowerShell examples in `README.md`.

## Production deploy (docker compose)

1. Set secrets in `.env` (never commit):
   - `POSTGRES_PASSWORD`, `JWT_SECRET` (32+ chars)
   - `APP_DOMAIN`, `CORS_ORIGINS` (exact frontend origin)
   - Email: local/self-host may use `MAIL_PROVIDER=smtp` + `SMTP_*`; **Render free requires `MAIL_PROVIDER=brevo` + `MAIL_API_KEY`** (SMTP ports blocked)
   - `COOKIE_SECURE=true` is forced in compose
2. Build & start:
   ```bash
   docker compose -f docker-compose.prod.yml up -d --build
   ```
3. Apply migrations (from a one-off container or bastion with network access to `db`):
   ```bash
   DATABASE_URL="postgres://wmp:...@db:5432/wmp?sslmode=disable" ./scripts/migrate.sh up
   ```
4. Smoke checks:
   - `https://$APP_DOMAIN/health` → `{"status":"ok"}`
   - `https://$APP_DOMAIN/ready` → `{"status":"ready"}`

## Worker topology

| Mode | Where | Env |
|------|-------|-----|
| `embedded` | API process starts outbox worker | local / single-node |
| `external` | Dedicated `worker` container | production compose |

## Backups

```bash
DATABASE_URL=... BACKUP_DIR=/var/backups/wmp AGE_RECIPIENT=age1... ./scripts/backup.sh
```

Restore **only** into staging first:
```bash
DATABASE_URL=postgres://...staging... ./scripts/restore.sh /var/backups/wmp/wmp-....sql.gz.age
```
Then verify `/ready` and sample queries before any promotion.

## Common incidents

| Symptom | Check |
|---------|-------|
| `/ready` 503 | DB connectivity, migrations applied, pool limits |
| Auth 429 | Rate limiter on auth/OTP routes; wait or inspect client IP |
| Emails not sent | Worker logs; on Render free set `MAIL_PROVIDER=brevo` + `MAIL_API_KEY`; local: Mailpit |
| Import fails | File ≤ 10 MiB, `.xlsx` MIME, OWNER/ADMIN role |

## Rollback

1. `docker compose -f docker-compose.prod.yml pull` previous image tag
2. Restart `api` + `worker`
3. If a migration must be reversed: `./scripts/migrate.sh down 1` (test on staging first)

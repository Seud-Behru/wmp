# WMP Operations Runbook

## 1. Local Development (Start / Stop)

```bash
docker compose up -d          # Starts PostgreSQL 18 on :5433 and Mailpit on :1025/:8025
cp .env.example .env          # Replace JWT_SECRET (32+ chars)
./scripts/migrate.sh up       # Windows PowerShell: .\scripts\migrate.ps1 -Direction up
go run ./cmd/api              # Starts API on :8080 with embedded outbox worker
```

Stop local services:
```bash
docker compose down           # Keeps pgdata volume; use 'docker compose down -v' ONLY to wipe local dev DB
```

## 2. Production Deployment (Start / Stop)

1. Prepare `.env` on the server (or mount Docker secrets via `<KEY>_FILE`):
   - `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB`, `DATABASE_URL`
   - `JWT_SECRET` (minimum 32 random bytes, e.g. `openssl rand -base64 48`)
   - `APP_DOMAIN` (e.g. `wmp.example.com`) and `CORS_ORIGINS` (exact origin, e.g. `https://wmp.example.com`)
   - `COOKIE_SECURE=true`, `SWAGGER_ENABLED=false`, `WORKER_MODE=external`, `LOG_LEVEL=info`
   - Email transport: `MAIL_PROVIDER=smtp` (`SMTP_*`), `MAIL_PROVIDER=brevo` + Brevo `MAIL_API_KEY`, or `MAIL_PROVIDER=appsscript` + `APPS_SCRIPT_URL` + shared-token `MAIL_API_KEY` (HTTPS relays for Render free tier)
2. Start / upgrade containers:
   ```bash
   docker compose -f docker-compose.prod.yml pull
   docker compose -f docker-compose.prod.yml --profile tools run --rm migrate
   docker compose -f docker-compose.prod.yml up -d --remove-orphans
   ```
3. Verify liveness & readiness:
   ```bash
   curl -fsS "https://${APP_DOMAIN}/health"   # {"status":"ok"}
   curl -fsS "https://${APP_DOMAIN}/ready"    # {"status":"ready"}
   ```
4. Stop production stack gracefully (waits for in-flight HTTP shutdown + worker drain):
   ```bash
   docker compose -f docker-compose.prod.yml stop
   ```

### Optional Telegram bot setup

1. Create a Telegram bot with BotFather. Configure `TELEGRAM_BOT_TOKEN`,
   `TELEGRAM_BOT_USERNAME` (without `@`), and a random
   `TELEGRAM_WEBHOOK_SECRET` of at least 32 letters, digits, `_`, or `-` on
   both the API and worker services. Render's Blueprint shares these values
   from `wmp-api` to `wmp-worker`.
2. Deploy the application and apply migrations. Register the webhook over
   HTTPS, using the same secret configured on the API:
   ```bash
   curl -fsS "https://api.telegram.org/bot${TELEGRAM_BOT_TOKEN}/setWebhook" \
     --data-urlencode "url=${APP_BASE_URL}/api/v1/telegram/webhook" \
     --data-urlencode "secret_token=${TELEGRAM_WEBHOOK_SECRET}"
   ```
3. An authenticated user calls `POST /api/v1/me/telegram/link`, opens the
   returned `linkUrl` in a **private** chat with the bot within 10 minutes,
   then enables the `telegram` channel for desired events in
   `PUT /api/v1/me/notification-prefs`. `GET /api/v1/me/telegram` reports link
   status; `DELETE /api/v1/me/telegram` unlinks the chat, disables Telegram
   preferences, and skips queued Telegram deliveries.
4. Verify a test notification arrives and inspect API/worker logs for
   `telegram_*` or `outbox_delivery_failed` events. Never place the bot token
   or webhook secret in source control or public logs.

## 3. Backups & Restores (`NFR-REL-02`, `NFR-REL-03`)

Full restore-drill instructions live in **[docs/backup-restore.md](backup-restore.md)**.

### Nightly encrypted backup (AES-256 GPG)
```bash
export BACKUP_PASSPHRASE_FILE=/run/secrets/backup_passphrase
export BACKUP_REMOTE_DEST=s3://wmp-prod-backups/nightly   # optional off-server copy
./scripts/backup.sh
```

### Non-destructive restore test (staging / disposable DB)
```bash
BACKUP_PASSPHRASE_FILE=/run/secrets/backup_passphrase \
  ./scripts/restore.sh ./backups/wmp-YYYYMMDDTHHMMSSZ.dump.gpg --verify-only
```

### Disaster-recovery full restore
```bash
docker compose -f docker-compose.prod.yml stop api worker
BACKUP_PASSPHRASE_FILE=/run/secrets/backup_passphrase \
  ./scripts/restore.sh ./backups/wmp-YYYYMMDDTHHMMSSZ.dump.gpg --yes
./scripts/migrate.sh up
docker compose -f docker-compose.prod.yml up -d api worker caddy
curl -fsS "https://${APP_DOMAIN}/ready"
```

## 4. Rotating Secrets

### Emergency admin account recovery

Use this local-only command when the password-reset email relay is unavailable. It connects directly to the Render database using its **External Database URL**; it is not included in the production Docker image.

```powershell
$env:DATABASE_URL = Read-Host "Render External Database URL"
go run ./cmd/recover-admin -new-email admin@example.com
Remove-Item Env:DATABASE_URL
```

Replace `admin@example.com` with the intended sign-in email. The command lists `ADMIN`/`OWNER` accounts in the default organization, asks you to select one, and requires explicit confirmation. For an `INVITED` account, it requires typing `ACTIVATE` and activates/verifies that account as part of recovery. It prompts for the temporary password without echoing it, updates only the selected account, requires a password change at next sign-in, clears login lockout, invalidates existing OTPs, revokes refresh sessions, and writes an audit event. Do not share the database URL or temporary password.

1. **`JWT_SECRET`** (invalidates active access tokens cleanly):
   - Generate a new >= 32-char secret (`openssl rand -base64 48`), update `.env` or `/run/secrets/jwt_secret`.
   - Restart `api`: `docker compose -f docker-compose.prod.yml up -d --force-recreate api`.
   - Existing users seamlessly refresh using their 7-day rotating refresh cookie or re-authenticate.
2. **`POSTGRES_PASSWORD` / `DATABASE_URL`**:
   - First execute `ALTER USER wmp WITH PASSWORD '<new-password>';` in PostgreSQL.
   - Update `POSTGRES_PASSWORD` and `DATABASE_URL` in `.env` / secrets, then recreate `api` and `worker`.
3. **`MAIL_API_KEY` / `SMTP_PASSWORD`**:
   - Create a new credential in Brevo/SMTP provider, update env/secret, recreate `api` and `worker`, then revoke the old key.
4. **`BACKUP_PASSPHRASE`**:
   - Update `BACKUP_PASSPHRASE_FILE` for future archives; retain the prior passphrase securely in your password vault until old retention archives expire.

## 5. Reading Logs

Both `api` and `worker` emit structured JSON logs (`log/slog`) to stdout with `request_id` correlation and **zero** passwords, tokens, OTPs, or email addresses:

```bash
# Follow API + worker logs
docker compose -f docker-compose.prod.yml logs -f api worker

# Filter errors or trace a specific request_id with jq
docker compose -f docker-compose.prod.yml logs --since 1h --no-log-prefix api \
  | jq 'select(.level == "ERROR" or .request_id == "<req-id>")'
```

## 6. Common Errors & Rollback

| Symptom | Likely Cause & Fix |
|---------|--------------------|
| `GET /ready` returns `503 NOT_READY` | PostgreSQL unreachable, pool exhausted, or `DATABASE_URL` mismatch. Check `docker compose -f docker-compose.prod.yml ps db` and `logs api`. |
| `429 RATE_LIMITED` on `/auth/*` or `/imports` | Per-IP rate limiter triggered (`20/min` auth, `10/min` OTP/imports, `120/min` API). Wait `Retry-After` seconds or verify Caddy `X-Forwarded-For`. |
| `409 VERSION_CONFLICT` | Optimistic concurrency `version` mismatch on task, project, work log, or period update. Fetch latest entity and retry with current `version`. |
| `422 NOT_ASSIGNED` on work log | User is not an active assignee of the task (`BR-05` DB composite FK). Assign user first via `PUT /api/v1/tasks/{id}/assignees`. |
| Startup fails: `CORS_ORIGINS must not contain '*' in production` | Set `CORS_ORIGINS` to explicit origin(s), e.g. `https://wmp.example.com`. |
| Emails stay `pending` in `outbox` | Ensure `worker` container is running (when `WORKER_MODE=external`) and verify `MAIL_PROVIDER` / `SMTP_*` / `MAIL_API_KEY`. |

### Image Rollback
If a manual deploy breaks `/ready`, `.github/workflows/ci.yml` automatically restores the previous `IMAGE_API`. To roll back manually:
```bash
export IMAGE_API=ghcr.io/seud-behru/wmp:<previous-sha>
docker compose -f docker-compose.prod.yml up -d --remove-orphans
curl -fsS "https://${APP_DOMAIN}/ready"
```

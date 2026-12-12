# Backup and Restore Verification (NFR-REL-02, NFR-REL-03)

## Automated Nightly Encrypted Backups

Run `scripts/backup.sh` nightly via cron or systemd timer on the production host. Every dump uses PostgreSQL custom format (`pg_dump --format=custom`), checks archive readability with `pg_restore --list`, encrypts locally with `gpg --symmetric --cipher-algo AES256`, deletes the unencrypted `.dump`, and optionally uploads **only** the encrypted `.dump.gpg` off-server (`BACKUP_REMOTE_DEST` supporting `s3://...`, `rclone` remote, or `scp`).

Example cron entry (02:00 EAT / 23:00 UTC daily):

```cron
0 23 * * * cd /opt/wmp && BACKUP_PASSPHRASE_FILE=/run/secrets/backup_passphrase BACKUP_REMOTE_DEST=s3://wmp-prod-backups/nightly ./scripts/backup.sh >> /var/log/wmp-backup.log 2>&1
```

## Quarterly / Pre-Release Restore Test Procedure

Run a non-destructive restore drill using `--verify-only` (creates a temporary database, restores the encrypted backup into it, asserts table row counts, and drops the temporary database without touching production data):

```bash
cd /opt/wmp
export BACKUP_PASSPHRASE_FILE=/run/secrets/backup_passphrase
chmod +x ./scripts/backup.sh ./scripts/restore.sh

# 1. Produce a fresh encrypted archive
./scripts/backup.sh

# 2. Verify non-destructive restore against a disposable database
LATEST_ARCHIVE=$(ls -1t ./backups/wmp-*.dump.gpg | head -n 1)
./scripts/restore.sh "${LATEST_ARCHIVE}" --verify-only
```

Expected verification output:
- `[backup] Completed safely: .../wmp-<timestamp>.dump.gpg`
- `[restore] Row-count verification on wmp_restore_verify_<epoch>:` showing non-error row counts for `users`, `projects`, `tasks`, `work_logs`, and `audit_log`
- `[restore] Verification PASSED. Temporary database will now be dropped.`

## Disaster Recovery (Full Restore)

```bash
cd /opt/wmp
docker compose -f docker-compose.prod.yml stop api worker
BACKUP_PASSPHRASE_FILE=/run/secrets/backup_passphrase ./scripts/restore.sh ./backups/<archive>.dump.gpg --yes
./scripts/migrate.sh up
docker compose -f docker-compose.prod.yml up -d api worker caddy
curl -fsS "https://${APP_DOMAIN}/ready"
```

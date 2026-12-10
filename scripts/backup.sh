#!/usr/bin/env bash
# Nightly logical backup of the WMP PostgreSQL database.
# Produces a gzipped SQL dump and optionally encrypts with age/GPG.
#
# Required env:
#   DATABASE_URL   postgres connection string
# Optional:
#   BACKUP_DIR     default: ./backups
#   RETAIN_DAYS    default: 14
#   AGE_RECIPIENT  if set, encrypt with age -r
#   GPG_RECIPIENT  if set (and no AGE_RECIPIENT), encrypt with gpg -r
set -euo pipefail

BACKUP_DIR="${BACKUP_DIR:-./backups}"
RETAIN_DAYS="${RETAIN_DAYS:-14}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$BACKUP_DIR"

if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "DATABASE_URL is required" >&2
  exit 1
fi

OUT_SQL="$BACKUP_DIR/wmp-${STAMP}.sql.gz"
echo "Backing up to $OUT_SQL"

pg_dump "$DATABASE_URL" --no-owner --no-acl --format=plain \
  | gzip -9 > "$OUT_SQL"

if [[ -n "${AGE_RECIPIENT:-}" ]]; then
  age -r "$AGE_RECIPIENT" -o "${OUT_SQL}.age" "$OUT_SQL"
  rm -f "$OUT_SQL"
  echo "Encrypted: ${OUT_SQL}.age"
elif [[ -n "${GPG_RECIPIENT:-}" ]]; then
  gpg --batch --yes -r "$GPG_RECIPIENT" -o "${OUT_SQL}.gpg" -e "$OUT_SQL"
  rm -f "$OUT_SQL"
  echo "Encrypted: ${OUT_SQL}.gpg"
else
  echo "Unencrypted dump written (set AGE_RECIPIENT or GPG_RECIPIENT for encryption)"
fi

# Prune old backups
find "$BACKUP_DIR" -type f -name 'wmp-*.sql.gz*' -mtime "+${RETAIN_DAYS}" -print -delete || true
echo "Backup complete."

#!/usr/bin/env bash
# Restore a WMP PostgreSQL dump produced by scripts/backup.sh.
# ALWAYS restore into a staging database first (NFR-REL-02/03).
#
# Usage:
#   DATABASE_URL=postgres://... ./scripts/restore.sh backups/wmp-YYYYMMDD.sql.gz
#   DATABASE_URL=postgres://... ./scripts/restore.sh backups/wmp-YYYYMMDD.sql.gz.age
set -euo pipefail

if [[ $# -lt 1 ]]; then
  echo "Usage: $0 <backup-file.sql.gz[.age|.gpg]>" >&2
  exit 1
fi

FILE="$1"

if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "DATABASE_URL is required" >&2
  exit 1
fi

if [[ ! -f "$FILE" ]]; then
  echo "File not found: $FILE" >&2
  exit 1
fi

echo "WARNING: This will apply SQL from $FILE to DATABASE_URL"
echo "Confirm this is a STAGING database. Continuing in 5 seconds..."
sleep 5

stream_dump() {
  case "$FILE" in
    *.sql.gz.age)
      age -d "$FILE" | gunzip
      ;;
    *.sql.gz.gpg)
      gpg --batch --decrypt "$FILE" | gunzip
      ;;
    *.sql.gz)
      gunzip -c "$FILE"
      ;;
    *.sql)
      cat "$FILE"
      ;;
    *)
      echo "Unrecognized backup format: $FILE" >&2
      exit 1
      ;;
  esac
}

stream_dump | psql "$DATABASE_URL" -v ON_ERROR_STOP=1
echo "Restore finished. Run application readiness checks (/ready) before promoting."

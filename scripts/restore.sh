#!/usr/bin/env bash
set -euo pipefail

# Encrypted PostgreSQL restore & verification script (NFR-REL-02, NFR-REL-03).
# Usage:
#   ./scripts/restore.sh <path/to/wmp-YYYYMMDDTHHMMSSZ.dump.gpg> --verify-only
#   ./scripts/restore.sh <path/to/wmp-YYYYMMDDTHHMMSSZ.dump.gpg> --yes

if [[ $# -lt 2 ]]; then
  echo "Usage: $0 <encrypted-dump.gpg|plain.dump> [--verify-only | --yes]" >&2
  exit 1
fi

ARCHIVE_PATH="$1"
MODE="$2"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
COMPOSE_FILE="${COMPOSE_FILE:-${REPO_ROOT}/docker-compose.prod.yml}"

if [[ ! -f "${ARCHIVE_PATH}" ]]; then
  echo "ERROR: Archive not found: ${ARCHIVE_PATH}" >&2
  exit 1
fi

TMP_DUMP="$(mktemp /tmp/wmp-restore-XXXXXX.dump)"
cleanup() {
  rm -f "${TMP_DUMP}"
}
trap cleanup EXIT

if [[ "${ARCHIVE_PATH}" == *.gpg ]]; then
  if [[ -n "${BACKUP_PASSPHRASE_FILE:-}" && -f "${BACKUP_PASSPHRASE_FILE}" ]]; then
    PASSPHRASE_ARG=(--passphrase-file "${BACKUP_PASSPHRASE_FILE}")
  elif [[ -n "${BACKUP_PASSPHRASE:-}" ]]; then
    PASSPHRASE_ARG=(--passphrase "${BACKUP_PASSPHRASE}")
  else
    echo "ERROR: BACKUP_PASSPHRASE or BACKUP_PASSPHRASE_FILE is required to decrypt ${ARCHIVE_PATH}" >&2
    exit 1
  fi
  echo "[restore] Decrypting archive..."
  gpg --batch --yes --pinentry-mode loopback --decrypt "${PASSPHRASE_ARG[@]}" \
    --output "${TMP_DUMP}" "${ARCHIVE_PATH}"
else
  cp "${ARCHIVE_PATH}" "${TMP_DUMP}"
fi

run_psql() {
  local db_name="$1"
  local sql="$2"
  if [[ -n "${DATABASE_URL:-}" ]] && command -v psql >/dev/null 2>&1; then
    psql "${DATABASE_URL}" -v ON_ERROR_STOP=1 -c "${sql}"
  else
    docker compose -f "${COMPOSE_FILE}" exec -T db \
      psql -U "${POSTGRES_USER:-wmp}" -d "${db_name}" -v ON_ERROR_STOP=1 -c "${sql}"
  fi
}

case "${MODE}" in
  --verify-only)
    VERIFY_DB="wmp_restore_verify_$(date -u +%s)"
    echo "[restore] Non-destructive restore test into temporary database ${VERIFY_DB}..."
    docker compose -f "${COMPOSE_FILE}" exec -T db \
      psql -U "${POSTGRES_USER:-wmp}" -d "${POSTGRES_DB:-wmp}" -v ON_ERROR_STOP=1 \
      -c "CREATE DATABASE \"${VERIFY_DB}\";"
    trap 'docker compose -f "${COMPOSE_FILE}" exec -T db psql -U "${POSTGRES_USER:-wmp}" -d "${POSTGRES_DB:-wmp}" -c "DROP DATABASE IF EXISTS \"${VERIFY_DB}\";" >/dev/null 2>&1 || true; cleanup' EXIT

    docker compose -f "${COMPOSE_FILE}" exec -T db \
      pg_restore -U "${POSTGRES_USER:-wmp}" -d "${VERIFY_DB}" --no-owner --no-acl < "${TMP_DUMP}"
    echo "[restore] Row-count verification on ${VERIFY_DB}:"
    docker compose -f "${COMPOSE_FILE}" exec -T db \
      psql -U "${POSTGRES_USER:-wmp}" -d "${VERIFY_DB}" -c \
      "SELECT 'users' AS table_name, count(*) FROM users
       UNION ALL SELECT 'projects', count(*) FROM projects
       UNION ALL SELECT 'tasks', count(*) FROM tasks
       UNION ALL SELECT 'work_logs', count(*) FROM work_logs
       UNION ALL SELECT 'audit_log', count(*) FROM audit_log;"
    echo "[restore] Verification PASSED. Temporary database will now be dropped."
    ;;
  --yes)
    echo "[restore] Restoring ${ARCHIVE_PATH} into live database ${POSTGRES_DB:-wmp}..."
    if [[ -n "${DATABASE_URL:-}" ]] && command -v pg_restore >/dev/null 2>&1; then
      pg_restore --clean --if-exists --no-owner --no-acl -d "${DATABASE_URL}" "${TMP_DUMP}"
      run_psql "${POSTGRES_DB:-wmp}" \
        "SELECT 'users' AS table_name, count(*) FROM users
         UNION ALL SELECT 'projects', count(*) FROM projects
         UNION ALL SELECT 'tasks', count(*) FROM tasks
         UNION ALL SELECT 'work_logs', count(*) FROM work_logs
         UNION ALL SELECT 'audit_log', count(*) FROM audit_log;"
    else
      docker compose -f "${COMPOSE_FILE}" exec -T db \
        pg_restore -U "${POSTGRES_USER:-wmp}" -d "${POSTGRES_DB:-wmp}" --clean --if-exists --no-owner --no-acl < "${TMP_DUMP}"
      run_psql "${POSTGRES_DB:-wmp}" \
        "SELECT 'users' AS table_name, count(*) FROM users
         UNION ALL SELECT 'projects', count(*) FROM projects
         UNION ALL SELECT 'tasks', count(*) FROM tasks
         UNION ALL SELECT 'work_logs', count(*) FROM work_logs
         UNION ALL SELECT 'audit_log', count(*) FROM audit_log;"
    fi
    echo "[restore] Full restore completed."
    ;;
  *)
    echo "ERROR: Specify --verify-only or --yes" >&2
    exit 1
    ;;
esac

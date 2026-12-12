#!/usr/bin/env bash
set -euo pipefail

# Nightly encrypted PostgreSQL backup (NFR-REL-02).
# Produces a verified custom-format pg_dump encrypted with AES-256 (gpg),
# prunes local archives past retention, and optionally ships the ciphertext off-server.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
BACKUP_DIR="${BACKUP_DIR:-${REPO_ROOT}/backups}"
RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-14}"
COMPOSE_FILE="${COMPOSE_FILE:-${REPO_ROOT}/docker-compose.prod.yml}"
TIMESTAMP="$(date -u +%Y%m%dT%H%M%SZ)"
RAW_DUMP="${BACKUP_DIR}/wmp-${TIMESTAMP}.dump"
ENC_DUMP="${RAW_DUMP}.gpg"

mkdir -p "${BACKUP_DIR}"
chmod 700 "${BACKUP_DIR}"

cleanup() {
  rm -f "${RAW_DUMP}"
}
trap cleanup EXIT

if [[ -n "${BACKUP_PASSPHRASE_FILE:-}" && -f "${BACKUP_PASSPHRASE_FILE}" ]]; then
  PASSPHRASE_ARG=(--passphrase-file "${BACKUP_PASSPHRASE_FILE}")
elif [[ -n "${BACKUP_PASSPHRASE:-}" ]]; then
  PASSPHRASE_ARG=(--passphrase "${BACKUP_PASSPHRASE}")
else
  echo "ERROR: BACKUP_PASSPHRASE or BACKUP_PASSPHRASE_FILE must be set so unencrypted backups are never stored." >&2
  exit 1
fi

if ! command -v gpg >/dev/null 2>&1; then
  echo "ERROR: gpg is required to encrypt backups." >&2
  exit 1
fi

echo "[backup] Starting logical dump at ${TIMESTAMP} UTC..."
if [[ -n "${DATABASE_URL:-}" ]] && command -v pg_dump >/dev/null 2>&1; then
  pg_dump --format=custom --no-owner --no-acl "${DATABASE_URL}" > "${RAW_DUMP}"
  pg_restore --list "${RAW_DUMP}" >/dev/null
else
  docker compose -f "${COMPOSE_FILE}" exec -T db \
    pg_dump -U "${POSTGRES_USER:-wmp}" -d "${POSTGRES_DB:-wmp}" --format=custom --no-owner --no-acl \
    > "${RAW_DUMP}"
  docker compose -f "${COMPOSE_FILE}" exec -T db pg_restore --list < "${RAW_DUMP}" >/dev/null
fi

echo "[backup] Encrypting archive with AES-256 -> ${ENC_DUMP}"
gpg --batch --yes --pinentry-mode loopback --symmetric --cipher-algo AES256 \
  "${PASSPHRASE_ARG[@]}" --output "${ENC_DUMP}" "${RAW_DUMP}"
rm -f "${RAW_DUMP}"
chmod 600 "${ENC_DUMP}"

# Off-server copy (only the encrypted .dump.gpg file is uploaded).
if [[ -n "${BACKUP_REMOTE_DEST:-}" ]]; then
  echo "[backup] Uploading encrypted archive to off-server destination..."
  if [[ "${BACKUP_REMOTE_DEST}" == s3://* ]]; then
    aws s3 cp "${ENC_DUMP}" "${BACKUP_REMOTE_DEST%/}/$(basename "${ENC_DUMP}")"
  elif command -v rclone >/dev/null 2>&1 && [[ "${BACKUP_REMOTE_DEST}" == *:* && "${BACKUP_REMOTE_DEST}" != *":/"* ]]; then
    rclone copyto "${ENC_DUMP}" "${BACKUP_REMOTE_DEST%/}/$(basename "${ENC_DUMP}")"
  else
    scp "${ENC_DUMP}" "${BACKUP_REMOTE_DEST%/}/$(basename "${ENC_DUMP}")"
  fi
fi

# Prune local backups older than BACKUP_RETENTION_DAYS
find "${BACKUP_DIR}" -maxdepth 1 -type f -name 'wmp-*.dump.gpg' -mtime +"${RETENTION_DAYS}" -delete

echo "[backup] Completed safely: ${ENC_DUMP}"

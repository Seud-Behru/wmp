#!/usr/bin/env bash
set -euo pipefail

DIRECTION="${1:-up}"
ARG="${2:-}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
ENV_FILE="${REPO_ROOT}/.env"

if [[ -f "${ENV_FILE}" ]]; then
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="${line%$'\r'}"
    [[ -z "${line}" || "${line}" == \#* ]] && continue
    if [[ "${line}" == *=* ]]; then
      k="${line%%=*}"
      v="${line#*=}"
      k="$(printf '%s' "${k}" | xargs)"
      v="${v%\"}"
      v="${v#\"}"
      v="${v%\'}"
      v="${v#\'}"
      if [[ -n "${k}" && -z "${!k:-}" ]]; then
        export "${k}=${v}"
      fi
    fi
  done < "${ENV_FILE}"
fi

if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "ERROR: DATABASE_URL must be set in environment or ${ENV_FILE}" >&2
  exit 1
fi

MIGRATIONS_DIR="${REPO_ROOT}/migrations"
case "${DIRECTION}" in
  up)
    if [[ -n "${ARG}" ]]; then
      CMD_ARGS=(-path "${MIGRATIONS_DIR}" -database "${DATABASE_URL}" up "${ARG}")
    else
      CMD_ARGS=(-path "${MIGRATIONS_DIR}" -database "${DATABASE_URL}" up)
    fi
    ;;
  down)
    STEPS="${ARG:-1}"
    CMD_ARGS=(-path "${MIGRATIONS_DIR}" -database "${DATABASE_URL}" down "${STEPS}")
    ;;
  version)
    CMD_ARGS=(-path "${MIGRATIONS_DIR}" -database "${DATABASE_URL}" version)
    ;;
  force)
    if [[ -z "${ARG}" ]]; then
      echo "ERROR: Usage: $0 force <version>" >&2
      exit 1
    fi
    CMD_ARGS=(-path "${MIGRATIONS_DIR}" -database "${DATABASE_URL}" force "${ARG}")
    ;;
  *)
    echo "ERROR: Unsupported direction '${DIRECTION}'. Use: up | down | version | force <version>" >&2
    exit 1
    ;;
esac

if command -v migrate >/dev/null 2>&1; then
  exec migrate "${CMD_ARGS[@]}"
elif command -v go >/dev/null 2>&1; then
  cd "${REPO_ROOT}"
  exec go run -tags "postgres" github.com/golang-migrate/migrate/v4/cmd/migrate@v4.18.2 "${CMD_ARGS[@]}"
elif command -v docker >/dev/null 2>&1; then
  exec docker run --rm --network host -v "${MIGRATIONS_DIR}:/migrations:ro" migrate/migrate:v4.18.2 \
    -path /migrations -database "${DATABASE_URL}" "${CMD_ARGS[@]:4}"
else
  echo "ERROR: Install golang-migrate ('migrate'), Go, or Docker to run migrations." >&2
  exit 1
fi

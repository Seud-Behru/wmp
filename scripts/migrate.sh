#!/usr/bin/env bash
# Linux counterpart to scripts/migrate.ps1
set -euo pipefail

DIRECTION="${1:-up}"
STEPS="${2:-0}"
FORCE_VERSION="${3:-0}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

if [[ -f "$REPO_ROOT/.env" ]]; then
  set -a
  # shellcheck disable=SC1091
  source <(grep -v '^#' "$REPO_ROOT/.env" | grep -v '^$' | sed 's/^/export /')
  set +a
fi

if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "DATABASE_URL must be set in environment or .env" >&2
  exit 1
fi

ARGS=(-path migrations -database "$DATABASE_URL")

case "$DIRECTION" in
  up)
    if [[ "$STEPS" -gt 0 ]]; then
      ARGS+=(up "$STEPS")
    else
      ARGS+=(up)
    fi
    ;;
  down)
    if [[ "$STEPS" -gt 0 ]]; then
      ARGS+=(down "$STEPS")
    else
      ARGS+=(down 1)
    fi
    ;;
  version)
    ARGS+=(version)
    ;;
  force)
    if [[ "$FORCE_VERSION" -le 0 ]]; then
      echo "Provide force version as third arg when using force" >&2
      exit 1
    fi
    ARGS+=(force "$FORCE_VERSION")
    ;;
  *)
    echo "Usage: $0 [up|down|version|force] [steps] [force_version]" >&2
    exit 1
    ;;
esac

cd "$REPO_ROOT"

if command -v migrate >/dev/null 2>&1; then
  migrate "${ARGS[@]}"
else
  go run -tags postgres github.com/golang-migrate/migrate/v4/cmd/migrate@v4.18.2 "${ARGS[@]}"
fi

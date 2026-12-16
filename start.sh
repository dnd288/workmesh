#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

PORT="${WORKMESH_PORT:-3090}"
BIND="${WORKMESH_BIND:-127.0.0.1}"
TAILSCALE=false
EXTRA_ARGS=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --tailscale)
      TAILSCALE=true
      shift
      ;;
    --port)
      PORT="$2"
      shift 2
      ;;
    --bind)
      BIND="$2"
      shift 2
      ;;
    *)
      EXTRA_ARGS+=("$1")
      shift
      ;;
  esac
done

if [[ ! -x "$SCRIPT_DIR/workmesh" ]]; then
  echo "[workmesh] Binary not found, building..."
  if [[ -d "$SCRIPT_DIR/web/src" ]] && command -v bun >/dev/null 2>&1; then
    (cd "$SCRIPT_DIR/web" && bun install && bun run build)
  fi
  go build -o "$SCRIPT_DIR/workmesh" ./cmd/workmesh
fi

ARGS=(serve --port "$PORT" --bind "$BIND")
if [[ "$TAILSCALE" == "true" ]]; then
  ARGS+=(--tailscale)
fi
ARGS+=("${EXTRA_ARGS[@]}")

exec "$SCRIPT_DIR/workmesh" "${ARGS[@]}"

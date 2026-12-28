#!/usr/bin/env bash
set -euo pipefail

# Start an isolated local dev/preview instance of im-xiaoming from this Git repo.
# Uses a dedicated dev port and repo-local data directory so it never touches
# your daily-driver production instance or data.

ROOT="$(cd "$(dirname "$0")/.." && pwd)"

HOST="${IM_XIAOMING_DEV_HOST:-127.0.0.1}"
PORT="${IM_XIAOMING_DEV_PORT:-20204}"
DATA_DIR="${IM_XIAOMING_DEV_DATA_DIR:-$ROOT/.dev-data}"
DO_BUILD=0
RESET_DATA=0
EXTRA_ARGS=()

usage() {
  cat <<'EOF'
Usage: ./scripts/dev.sh [options] [-- <extra im-xiaoming flags>]

Options:
  --build             Rebuild frontend + Go binary before starting (skips full test suite)
  --port <port>       Listen port (default: 20204, env: IM_XIAOMING_DEV_PORT)
  --host <host>       Bind host (default: 127.0.0.1, env: IM_XIAOMING_DEV_HOST)
  --data-dir <dir>    Isolated dev data dir (default: <repo>/.dev-data)
  --reset             Wipe the dev data directory before starting (only under .dev-data or /tmp)
  -h, --help          Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --build)
      DO_BUILD=1
      shift
      ;;
    --port)
      PORT="${2:?missing value for --port}"
      shift 2
      ;;
    --host)
      HOST="${2:?missing value for --host}"
      shift 2
      ;;
    --data-dir)
      DATA_DIR="${2:?missing value for --data-dir}"
      shift 2
      ;;
    --reset)
      RESET_DATA=1
      shift
      ;;
    --)
      shift
      EXTRA_ARGS+=("$@")
      break
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ "$RESET_DATA" -eq 1 ]]; then
  case "$DATA_DIR" in
    "$ROOT/.dev-data"|"$ROOT/.dev-data/"*|/tmp/*)
      echo "[dev] Resetting dev data dir: $DATA_DIR"
      rm -rf "$DATA_DIR"
      ;;
    *)
      echo "Refusing --reset on non-dev path: $DATA_DIR" >&2
      exit 1
      ;;
  esac
fi

if [[ "$DO_BUILD" -eq 1 || ! -x "$ROOT/bin/im-xiaoming" ]]; then
  echo "[dev] Building frontend and Go binary..."
  (cd "$ROOT/web" && npm run build)
  "$ROOT/scripts/build-nodes.sh" "$ROOT/web/dist/dl"
  rm -rf "$ROOT/internal/webui/dist"
  cp -r "$ROOT/web/dist" "$ROOT/internal/webui/dist"
  touch "$ROOT/internal/webui/dist/.gitkeep"
  mkdir -p "$ROOT/bin"
  (cd "$ROOT" && ./scripts/go.sh build -o bin/im-xiaoming.new ./cmd/im-xiaoming && mv -f bin/im-xiaoming.new bin/im-xiaoming)
fi

mkdir -p "$DATA_DIR"
echo "[dev] Starting isolated im-xiaoming dev instance:"
echo "      URL:      http://${HOST}:${PORT}"
echo "      DataDir:  ${DATA_DIR}"
echo "      Binary:   ${ROOT}/bin/im-xiaoming"

exec "$ROOT/bin/im-xiaoming" \
  --host "$HOST" \
  --port "$PORT" \
  --data-dir "$DATA_DIR" \
  "${EXTRA_ARGS[@]}"

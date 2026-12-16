#!/usr/bin/env bash
set -euo pipefail

# One-way local publish/upgrade script:
#   Git repo -> build -> atomic install to ~/.local/bin (with .prev backup) -> optional systemd restart.

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
INSTALL_DIR="${IM_XIAOMING_INSTALL_DIR:-$HOME/.local/bin}"
SERVICE_NAME="${IM_XIAOMING_SERVICE:-im-xiaoming.service}"

SKIP_BUILD=0
SKIP_TESTS=0
NO_RESTART=0
ROLLBACK=0

usage() {
  cat <<'EOF'
Usage: ./scripts/install.sh [options]

Options:
  --skip-build        Install existing bin/ artifacts without rebuilding
  --skip-tests        Build frontend + binaries without running full test suites
  --no-restart        Install binaries only; do not restart systemd user service
  --rollback          Restore previous *.prev binaries in install dir and restart service
  --install-dir <dir> Target directory (default: ~/.local/bin, env: IM_XIAOMING_INSTALL_DIR)
  --service <unit>    Systemd user unit to restart (default: im-xiaoming.service, env: IM_XIAOMING_SERVICE)
  -h, --help          Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-build)
      SKIP_BUILD=1
      shift
      ;;
    --skip-tests)
      SKIP_TESTS=1
      shift
      ;;
    --no-restart)
      NO_RESTART=1
      shift
      ;;
    --rollback)
      ROLLBACK=1
      shift
      ;;
    --install-dir)
      INSTALL_DIR="${2:?missing value for --install-dir}"
      shift 2
      ;;
    --service)
      SERVICE_NAME="${2:?missing value for --service}"
      shift 2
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

atomic_install() {
  local src="$1"
  local dst="$2"
  local tmp="${dst}.new.$$"

  if [[ ! -x "$src" ]]; then
    echo "Missing executable artifact: $src" >&2
    exit 1
  fi
  if [[ -f "$dst" ]]; then
    cp -p "$dst" "$tmp"
    mv -f "$tmp" "${dst}.prev"
  fi
  install -m 0755 "$src" "$tmp"
  mv -f "$tmp" "$dst"
}

atomic_rollback() {
  local dst="$1"
  local prev="${dst}.prev"
  if [[ ! -x "$prev" ]]; then
    echo "No rollback backup found at $prev" >&2
    exit 1
  fi
  local tmp="${dst}.rollback.$$"
  install -m 0755 "$prev" "$tmp"
  mv -f "$tmp" "$dst"
  echo "[rollback] Restored $dst from $prev"
}

restart_service_if_needed() {
  if [[ "$NO_RESTART" -eq 1 ]]; then
    echo "[install] Skipping service restart (--no-restart)."
    return 0
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "[install] systemctl not found; skipping service restart."
    return 0
  fi
  if ! systemctl --user list-unit-files "$SERVICE_NAME" 2>/dev/null | grep -Fq "$SERVICE_NAME"; then
    echo "[install] User service $SERVICE_NAME not installed yet; skipping restart."
    return 0
  fi

  if systemctl --user is-active --quiet "$SERVICE_NAME"; then
    echo "[install] Restarting $SERVICE_NAME..."
    systemctl --user restart "$SERVICE_NAME"
    sleep 1
    if systemctl --user is-active --quiet "$SERVICE_NAME"; then
      echo "[install] $SERVICE_NAME is active and running."
    else
      echo "[install] ERROR: $SERVICE_NAME failed to stay active!" >&2
      systemctl --user status "$SERVICE_NAME" --no-pager -n 20 >&2 || true
      echo "You can roll back with: ./scripts/install.sh --rollback" >&2
      exit 1
    fi
  else
    echo "[install] $SERVICE_NAME is installed but not currently active (not auto-started)."
    echo "          Start it with: systemctl --user enable --now $SERVICE_NAME"
  fi
}

mkdir -p "$INSTALL_DIR"
# A switch worker inherits the locked descriptor through install and rollback.
lock="$INSTALL_DIR/.im-xiaoming.release.lock"
if [[ ! /proc/$$/fd/9 -ef "$lock" ]]; then
  exec 9>>"$lock"
fi
flock 9
if [[ "$INSTALL_DIR" -ef "$HOME/.local/bin" && "$ROLLBACK" == 0 && -f "$INSTALL_DIR/im-xiaoming" ]]; then
  export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$UID}"
  pid=$(systemctl --user show "$SERVICE_NAME" -p MainPID --value)
  if [[ ! "$pid" =~ ^[0-9]+$ ]] || {
    [[ "$pid" != 0 ]] && ! cmp -s "/proc/$pid/exe" "$INSTALL_DIR/im-xiaoming"
  }; then
    echo "Unverified or pending installation. Preserving both backups." >&2
    exit 1
  fi
fi

if [[ "$ROLLBACK" -eq 1 ]]; then
  atomic_rollback "$INSTALL_DIR/im-xiaoming"
  if [[ -x "$INSTALL_DIR/acp-studio-agent.prev" ]]; then
    atomic_rollback "$INSTALL_DIR/acp-studio-agent"
  fi
  restart_service_if_needed
  exit 0
fi

if [[ "$SKIP_BUILD" -eq 0 ]]; then
  if [[ "$SKIP_TESTS" -eq 1 ]]; then
    echo "[install] Building frontend + binaries (--skip-tests)..."
    (cd "$ROOT/web" && npm run typecheck && npm run build)
    rm -rf "$ROOT/internal/webui/dist"
    cp -r "$ROOT/web/dist" "$ROOT/internal/webui/dist"
    touch "$ROOT/internal/webui/dist/.gitkeep"
    mkdir -p "$ROOT/bin"
    (cd "$ROOT" && ./scripts/go.sh vet ./... && \
      ./scripts/go.sh build -o bin/acp-studio-agent.new ./cmd/acp-studio-agent && mv -f bin/acp-studio-agent.new bin/acp-studio-agent && \
      ./scripts/go.sh build -o bin/im-xiaoming.new ./cmd/im-xiaoming && mv -f bin/im-xiaoming.new bin/im-xiaoming)
  else
    echo "[install] Running full build and tests (./scripts/build.sh)..."
    "$ROOT/scripts/build.sh"
  fi
else
  echo "[install] Using existing binaries in $ROOT/bin (--skip-build)."
fi

echo "[install] Installing binaries to $INSTALL_DIR..."
atomic_install "$ROOT/bin/im-xiaoming" "$INSTALL_DIR/im-xiaoming"
if [[ -x "$ROOT/bin/acp-studio-agent" ]]; then
  atomic_install "$ROOT/bin/acp-studio-agent" "$INSTALL_DIR/acp-studio-agent"
fi

ls -lh "$INSTALL_DIR/im-xiaoming" "$INSTALL_DIR/acp-studio-agent" 2>/dev/null || true
restart_service_if_needed
echo "[install] Done!"

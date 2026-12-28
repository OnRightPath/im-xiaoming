#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/web/dist/dl}"
mkdir -p "$OUT"

targets=(
  "linux amd64"
  "linux arm64"
  "darwin amd64"
  "darwin arm64"
  "windows amd64"
  "windows arm64"
)

for target in "${targets[@]}"; do
  read -r goos goarch <<<"$target"
  suffix=""
  if [[ "$goos" == "windows" ]]; then
    suffix=".exe"
  fi
  output="$OUT/im-node-$goos-$goarch$suffix"
  echo "[im-node] $goos/$goarch"
  (cd "$ROOT" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" ./scripts/go.sh build -trimpath -ldflags="-s -w" -o "$output.new" ./cmd/im-node)
  mv -f "$output.new" "$output"
done

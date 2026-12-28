#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/web/dist/dl}"
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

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
  name="im-node-$goos-$goarch"
  echo "[im-node] $goos/$goarch"
  if [[ "$goos" == "windows" ]]; then
    output="$OUT/$name.exe"
    (cd "$ROOT" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" ./scripts/go.sh build -trimpath -ldflags="-s -w" -o "$output.new" ./cmd/im-node)
    mv -f "$output.new" "$output"
  else
    staged="$stage/$name"
    archive="$OUT/$name.tar.gz"
    (cd "$ROOT" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" ./scripts/go.sh build -trimpath -ldflags="-s -w" -o "$staged" ./cmd/im-node)
    chmod 0755 "$staged"
    COPYFILE_DISABLE=1 tar -C "$stage" -czf "$archive.new" "$name"
    mv -f "$archive.new" "$archive"
    rm -f "$staged" "$OUT/$name"
  fi
done

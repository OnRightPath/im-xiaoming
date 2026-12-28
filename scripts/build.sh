#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

echo "[1/4] Building im 小明 frontend..."
(cd "$ROOT/web" && npm run typecheck && npm test && npm run build)

echo "[2/4] Building portable im-node downloads and embedding web/dist..."
"$ROOT/scripts/build-nodes.sh" "$ROOT/web/dist/dl"
rm -rf "$ROOT/internal/webui/dist"
cp -r "$ROOT/web/dist" "$ROOT/internal/webui/dist"
touch "$ROOT/internal/webui/dist/.gitkeep"

echo "[3/4] Running Go static analysis (go vet) and test suite..."
(cd "$ROOT" && ./scripts/go.sh vet ./... && ./scripts/go.sh test -count=1 ./...)

echo "[4/4] Building single-binary im-xiaoming and acp-studio-agent..."
mkdir -p "$ROOT/bin"
(cd "$ROOT" && ./scripts/go.sh build -o bin/acp-studio-agent.new ./cmd/acp-studio-agent && mv -f bin/acp-studio-agent.new bin/acp-studio-agent)
(cd "$ROOT" && ./scripts/go.sh build -o bin/im-xiaoming.new ./cmd/im-xiaoming && mv -f bin/im-xiaoming.new bin/im-xiaoming)

echo "Done! Binaries ready in $ROOT/bin"
ls -lh "$ROOT/bin"

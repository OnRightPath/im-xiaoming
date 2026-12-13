#!/usr/bin/env bash
set -euo pipefail
if command -v go >/dev/null 2>&1; then
  exec go "$@"
elif [ -x "${HOME}/go-toolchain/go/bin/go" ]; then
  exec "${HOME}/go-toolchain/go/bin/go" "$@"
else
  echo "go binary not found" >&2
  exit 127
fi

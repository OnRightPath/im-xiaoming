#!/usr/bin/env bash
# Local fake remote and fake user bus. Never touch the real service.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export HOME="$tmp" PATH="$tmp/mock:$PATH" OPS="$tmp/mock" TEST_PID=$$
live="$HOME/.local/bin"
mkdir -p "$live" "$OPS" "$tmp/src/scripts"
cp "/proc/$$/exe" "$live/im-xiaoming"
cp /bin/true "$live/acp-studio-agent"
cp "$root/scripts/"{release,install}.sh "$tmp/src/scripts/"
cd "$tmp/src"
touch "$OPS/im_xiaoming_switch.sh" "$OPS/im_xiaoming_status.py" "$OPS/npm" scripts/go.sh
cat > "$OPS/systemctl" <<'MOCK'
#!/bin/bash
case "$2" in
  show) echo "$TEST_PID" ;;
  is-active) test -f "$HOME/queued" ;;
  stop) mv "$HOME/queued" "$HOME/old" ;;
esac
MOCK
cat > "$OPS/systemd-run" <<'MOCK'
#!/bin/bash
echo "$*" > "$HOME/queued"
MOCK
cat > scripts/build.sh <<'MOCK'
#!/bin/bash
mkdir bin
cp /bin/true bin/im-xiaoming
cp /bin/false bin/acp-studio-agent
MOCK
chmod +x "$OPS/"* scripts/*.sh
mkdir web
touch web/.keep
git init -q -b main
git config user.name Test
git config user.email test@example.org
git add scripts web
git commit -qm A
git clone -q --bare . "$tmp/remote"
git remote add origin "$tmp/remote"
./scripts/release.sh
git commit -qm B --allow-empty
git push -q origin main
./scripts/release.sh
grep -q "$(git rev-parse HEAD~)" "$HOME/old"
grep -q "$(git rev-parse HEAD)" "$HOME/queued"
cmp "/proc/$$/exe" "$live/im-xiaoming"
[[ ! -e "$live/im-xiaoming.prev" ]]
cd "$HOME/.local/state/im-xiaoming/releases/$(git rev-parse HEAD)".*
exec 9>>"$live/.im-xiaoming.release.lock"
flock 9
./scripts/install.sh --skip-build --no-restart
if ./scripts/install.sh --skip-build --no-restart; then exit 1; fi
cmp "/proc/$$/exe" "$live/im-xiaoming.prev"
cmp /bin/true "$live/acp-studio-agent.prev"
./scripts/install.sh --rollback --no-restart
cmp "/proc/$$/exe" "$live/im-xiaoming"
cmp /bin/true "$live/acp-studio-agent"

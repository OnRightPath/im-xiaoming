#!/usr/bin/env bash
# Queue the exact published main commit from a private, tested checkout.
set -euo pipefail
umask 077
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$UID}"
export TMPDIR="${TMPDIR:-/var/tmp}"
ops="${OPS:-$HOME/.self-evolve/skills/im-xiaoming-ops/scripts}"
state="$HOME/.local/state/im-xiaoming/releases"
live="$HOME/.local/bin"
mkdir -p "$state"
exec 9>>"$live/.im-xiaoming.release.lock"
flock 9
cd "$(dirname "$0")/.."
git fetch origin main
commit=$(git rev-parse FETCH_HEAD)
[[ $(git rev-parse HEAD) == "$commit" ]] || { echo "Update to origin/main first"; exit 1; }
if [[ -f "$state/target" ]]; then
  git merge-base --is-ancestor "$(cat "$state/target")" "$commit"
fi
tree=$(mktemp -d "$state/$commit.XXXXXXXX")
git worktree add --detach "$tree" "$commit"
cd "$tree"
(cd web && npm ci)
./scripts/build.sh
./scripts/go.sh test -race -count=1 ./internal/kernel/actor ./internal/kernel/journal ./internal/kernel/projection ./internal/adapter/acp
git diff --exit-code HEAD
[[ $(git ls-remote --exit-code origin refs/heads/main) == "$commit"$'\t'refs/heads/main ]] || {
  echo "Remote main changed during build. Retry with the latest main."
  exit 1
}
sha() { sha256sum "$1" | cut -d' ' -f1; }
old=$(sha "$live/im-xiaoming")
agent=$(sha "$live/acp-studio-agent")
new=$(sha bin/im-xiaoming)
next=$(sha bin/acp-studio-agent)
pid=$(systemctl --user show im-xiaoming.service -p MainPID --value)
cmp -s "/proc/$pid/exe" "$live/im-xiaoming"
legacy=$(systemctl --user list-units --no-legend 'im-xiaoming-switch-*')
[[ -z "$legacy" ]] || { echo "Legacy switch active"; exit 1; }
unit=im-xiaoming-switch.service
[[ -r "$ops/im_xiaoming_switch.sh" && -r "$ops/im_xiaoming_status.py" ]]
if systemctl --user is-active --quiet "$unit"; then
  systemctl --user stop "$unit"
fi
printf '%s\n' "$commit" > "$state/target.tmp"
mv "$state/target.tmp" "$state/target"
if [[ "$old" == "$new" && "$agent" == "$next" ]]; then
  ln -s "$tree" "$state/active.$$"
  mv -Tf "$state/active.$$" "$state/active"
  echo "Already installed"
  exit 0
fi
systemd-run --user --collect --unit="$unit" --setenv="IM_XIAOMING_REPO=$tree" \
  /usr/bin/bash "$ops/im_xiaoming_switch.sh" "$old" "$new" "$agent" "$next"
echo "Queued $commit in $tree"

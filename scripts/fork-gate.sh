#!/usr/bin/env bash
# The fork's release gate (kickinrad/agent-deck#33): the four static stages of
# verify-docker.sh, then plain `go test` (no race detector) on the Go packages
# changed since the previous fork tag. Every container is capped at 8 GB and
# 4 CPUs and runs with an init process.
#
# Usage: scripts/fork-gate.sh
# Output: one 'STAGE <name> OK|FAIL' line per stage; the full log path on stderr.
# Exit: 0 when every stage passed, non-zero otherwise.
set -uo pipefail

DOCKER_BIN=${FORK_GATE_DOCKER:-docker}
CAPS=(--init --memory=8g --memory-swap=8g --cpus=4)

# verify-docker.sh calls this script back as its docker binary, so its
# containers get the same caps without a change to that file.
if [ "${1:-}" = run ]; then
  shift
  exec "$DOCKER_BIN" run "${CAPS[@]}" "$@"
fi

SELF=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/$(basename "${BASH_SOURCE[0]}")
ROOT=$(dirname "$(dirname "$SELF")")
cd "$ROOT" || exit 2

# The newest fork tag behind HEAD; a tag on HEAD itself is the release in hand.
BASE=$(git tag --list 'v*-kickinrad.*' --merged HEAD --no-contains HEAD --sort=-v:refname | head -n 1)
[ -n "$BASE" ] || { echo "fork-gate: no earlier v*-kickinrad.* tag behind HEAD" >&2; exit 2; }

LOG=$(mktemp "${TMPDIR:-/tmp}/fork-gate.XXXXXX.log") || exit 2
echo "fork-gate: base=$BASE log=$LOG" >&2

DOCKER="$SELF" scripts/verify-docker.sh --stages gofmt,build,vet,lint 2>&1 |
  tee "$LOG" | grep --line-buffered '^STAGE '
rc=${PIPESTATUS[0]}

# Packages owning a changed Go file or anything under cmd/ or internal/
# (testdata, embedded assets). A module change means every package.
dirs=$(git diff --name-only "$BASE" HEAD | while read -r f; do
  case $f in
    go.mod | go.sum) echo ... ;;
    *.go | cmd/* | internal/*)
      d=$(dirname "$f")
      while [ "$d" != . ] && ! compgen -G "$d/*.go" >/dev/null; do d=$(dirname "$d"); done
      [ "$d" = . ] || echo "$d"
      ;;
  esac
done | sort -u)

if [ -z "$dirs" ]; then
  echo "STAGE test OK (no Go packages changed since $BASE)"
  exit "$rc"
fi
if grep -qx '\.\.\.' <<<"$dirs"; then
  pkgs=./...
else
  pkgs=$(sed 's|^|./|' <<<"$dirs" | tr '\n' ' ')
fi
echo "fork-gate: testing $pkgs" >>"$LOG"

GOVER=$(awk '$1 == "toolchain" { sub(/^go/, "", $2); print $2; exit }' go.mod)
[ -n "$GOVER" ] || GOVER=$(awk '$1 == "go" { print $2; exit }' go.mod)

# The container has no network for modules: fill the host cache it mounts.
# The tests run as the host user, who can read that cache whatever its modes.
go mod download >>"$LOG" 2>&1 || { echo "STAGE test FAIL (go mod download, see $LOG)"; exit 1; }

# shellcheck disable=SC2016 # expanded inside the container, not here
SCRIPT='set -euo pipefail
apt-get update -qq >/dev/null
apt-get install -y -qq tmux zoxide >/dev/null
useradd --create-home --non-unique --uid "$HOST_UID" verify
# Debian resets PATH in login shells, which hides the stub agents that tests put first on it.
sed -i "s/PATH=.*/:/" /etc/profile
mkdir /work
tar -C /src --exclude=./.git --exclude=./.worktrees --exclude=./.claude/worktrees -cf - . | tar -C /work -xf -
chown -R verify:verify /work
cd /work
exec setpriv --reuid="$HOST_UID" --regid="$(id -g verify)" --clear-groups env HOME=/home/verify bash -c '\''
  set -euo pipefail
  # A test package may exist only behind build tags; go test rejects those.
  list=$(go list -e -f "{{if or .GoFiles .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}" $PKGS)
  # These two hold thousands of tests that mostly wait, and no longer fit one
  # time limit. Each runs in parts by test name. The last part skips what the
  # others ran, so it also takes every name that no pattern lists.
  big=$(grep -E "/(cmd/agent-deck|internal/session)\$" <<<"$list" || true)
  rest=$(grep -vE "/(cmd/agent-deck|internal/session)\$" <<<"$list" || true)
  BINS=$(mktemp -d)
  export BINS
  part() {
    local pkg=$1 flag=$2 names=$3 slot=$4 name start=$SECONDS
    name=$(basename "$pkg")
    # Its own temp folder, under /tmp since a guard trusts no other place, and
    # short since some tests put a socket there. One test in session A-C bounds
    # a command to the length it has with plain /tmp.
    export TMPDIR=/tmp/$slot
    [ "$name$names" != sessionA-C ] || TMPDIR=/tmp
    mkdir -p "$TMPDIR"
    cd "$(go list -f "{{.Dir}}" "$pkg")" || return 1
    if "$BINS/$name.test" -test.timeout=30m "-test.$flag=^Test[$names]" >"$BINS/$name$names.log" 2>&1; then
      echo "ok   $pkg $flag $names $((SECONDS - start))s"
    else
      cat "$BINS/$name$names.log"
      echo "FAIL $pkg $flag $names $((SECONDS - start))s"
      return 1
    fi
  }
  export -f part
  rc=0
  for pkg in $big; do
    go test -c -o "$BINS/$(basename "$pkg").test" "$pkg"
  done
  slot=0
  for pkg in $big; do
    for names in "run A-C" "run D-H" "run I-I" "run J-P" "run Q-R" "skip A-R"; do printf "%s %s %x\n" "$pkg" "$names" $((slot++)); done
  done | xargs -r -P 6 -L 1 bash -c "part \"\$@\"" _ || rc=1
  [ -z "$rest" ] || go test -p 4 -timeout 30m $rest || rc=1
  exit "$rc"
'\'''

if "$DOCKER_BIN" run --rm "${CAPS[@]}" \
  -v "$ROOT":/src:ro -v "$(go env GOMODCACHE)":/gomod:ro \
  -e HOST_UID="$(id -u)" -e PKGS="$pkgs" -e GOMODCACHE=/gomod -e GOPROXY=off -e GOTOOLCHAIN=local \
  -e GOFLAGS='-mod=readonly -buildvcs=false' \
  -e AGENTDECK_SKIP_UPDATE_CHECK=1 -e AGENTDECK_TEST_CONTAINER=1 -e PERF_BUDGET_MULTIPLIER=2.0 \
  "golang:${GOVER}-bookworm" bash -c 'export PATH=$PATH:/usr/local/go/bin; '"$SCRIPT" >>"$LOG" 2>&1; then
  echo "STAGE test OK"
else
  echo "STAGE test FAIL"
  grep -E '^(FAIL|panic:)|^\s*--- FAIL' "$LOG" | head -n 40
  rc=1
fi
exit "$rc"

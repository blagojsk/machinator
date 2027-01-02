#!/usr/bin/env bash
# Runs check-module-path.sh against fixture modules, with a tag given and with a stand-in for next-version.sh.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com
git init --quiet
git commit --quiet --allow-empty -m first
head=$(git rev-parse HEAD)
pass=0
fail=0

# check <name> <module path> <expected exit> <text the error must carry, or ""> [tag]
check() {
  local name=$1 path=$2 want_rc=$3 want_err=$4 rc=0
  shift 4
  printf 'module %s\n\ngo 1.27\n' "$path" > go.mod
  "$here/check-module-path.sh" "$@" > /dev/null 2> err || rc=$?
  if [ "$rc" = "$want_rc" ] && { [ -z "$want_err" ] || grep -qF -- "$want_err" err; }; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL: $name: exit $rc, want $want_rc: $(cat err)"
  fi
}

# answers <exit> [tag] makes the stand-in print the tag, if any, and exit so.
answers() {
  {
    echo '#!/bin/sh'
    echo "[ \"\$1 \$2\" = \"--at $head\" ] || exit 9"
    [ $# -lt 2 ] || echo "echo $2"
    echo "exit $1"
  } > next
  chmod +x next
  export NEXT_VERSION="$work/next"
}

check 'major 0' example.com/m 0 '' v0.9.0
check 'major 1' example.com/m 0 '' v1.4.2
check 'major 2 without /v2' example.com/m 1 'v2.0.0 needs a module path that ends in /v2, not example.com/m' v2.0.0
check 'major 2 with /v2' example.com/m/v2 0 '' v2.0.1
check 'major 3 with /v2' example.com/m/v2 1 'ends in /v3' v3.0.0
check 'major 1 with /v2' example.com/m/v2 1 'without a /vN' v1.9.0
check 'two digits' example.com/m/v12 0 '' v12.0.0
check 'no version tag' example.com/m 1 'v2 is no version tag' v2

answers 0 v2.0.0
check 'the next version needs /v2' example.com/m 1 'ends in /v2'
check 'the next version has /v2' example.com/m/v2 0 ''
answers 3
check 'nothing to release' example.com/m 0 ''
answers 3 v2.0.0
check 'released already, without /v2' example.com/m 1 'ends in /v2'
answers 2
check 'the lookup fails' example.com/m/v2 1 'could not run'

echo "check-module-path: $pass passed, $fail failed"
[ "$fail" = 0 ]

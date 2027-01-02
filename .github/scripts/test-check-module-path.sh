#!/usr/bin/env bash
# Runs check-module-path.sh against fixture modules, with the tag given.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
pass=0
fail=0

# check <module path> <tag> <expected exit>
check() {
  local rc=0
  printf 'module %s\n\ngo 1.27\n' "$1" > go.mod
  "$here/check-module-path.sh" "$2" > /dev/null 2>&1 || rc=$?
  if [ "$rc" = "$3" ]; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL: $1 at $2: exit $rc, want $3"
  fi
}

check example.com/m v0.9.0 0
check example.com/m v1.4.2 0
check example.com/m v2.0.0 1
check example.com/m/v2 v2.0.1 0
check example.com/m/v2 v3.0.0 1
check example.com/m/v2 v1.9.0 1
check example.com/m/v12 v12.0.0 0
check example.com/m v2 1

echo "check-module-path: $pass passed, $fail failed"
[ "$fail" = 0 ]

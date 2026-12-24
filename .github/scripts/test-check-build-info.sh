#!/usr/bin/env bash
# Builds a throwaway module in a repository of its own, so the check reads what this Go really stamps.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="${CHECK_BUILD_INFO:-$here/check-build-info.sh}"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GOWORK=off GOFLAGS=
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com

repo="$work/repo"
mkdir "$repo"
cd "$repo"
git init --quiet
printf 'module example.com/fixture\n\ngo 1.27\n' > go.mod
printf 'package main\n\nfunc main() {}\n' > main.go
git add go.mod main.go
git commit --quiet -m first
git tag -a v1.0.0 -m v1.0.0

# check <name> <binary> <tag> <expected exit> [text the error must carry]
check() {
  local name=$1 binary=$2 tag=$3 want_rc=$4 want_err=${5:-} rc=0
  "$script" "$binary" "$tag" > /dev/null 2> "$work/err" || rc=$?
  local err_ok=yes
  [ -z "$want_err" ] || grep -qF -- "$want_err" "$work/err" || err_ok=no
  if [ "$rc" = "$want_rc" ] && [ "$err_ok" = yes ]; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL: $name (exit $rc, stderr: $(cat "$work/err"))"
  fi
}

go build -trimpath -o "$work/clean" .
go build -o "$work/untrimmed" .
: > untracked
go build -trimpath -o "$work/dirty" .
rm untracked

check "a clean tagged build passes" "$work/clean" v1.0.0 0
check "a dirty tree fails" "$work/dirty" v1.0.0 1 "version v1.0.0+dirty, not v1.0.0"
check "a build without -trimpath fails" "$work/untrimmed" v1.0.0 1 "built without -trimpath"

git commit --quiet --allow-empty -m second
go build -trimpath -o "$work/past" .
git tag v1.0.1
check "a binary built before the tag existed fails" "$work/past" v1.0.1 1 "not v1.0.1"
git tag -f v1.0.0 > /dev/null 2>&1
check "a binary of another commit than the tag's fails" "$work/clean" v1.0.0 1 "not v1.0.0's commit"
check "a tag the checkout does not have fails" "$work/clean" v9.9.9 1 "no tag v9.9.9"

git commit --quiet --allow-empty -m third
git tag -a v2.0.0 -m v2.0.0
go build -trimpath -o "$work/major" .
check "a v2 tag on a module path without /v2 names the cause" "$work/major" v2.0.0 1 \
  "without /v2; move the module path first"

# Every goreleaser build runs the check, so a build added without it does not publish unchecked.
config="$here/../../.goreleaser.yaml"
builds=$(awk '/^[A-Za-z_]+:/ { s = $1 } s == "builds:" && /^  - / { n++ } END { print n + 0 }' "$config")
hooks=$(grep -cF -- '- cmd: .github/scripts/check-build-info.sh {{ .Path }} {{ .Tag }}' "$config" || true)
if [ "$builds" -gt 0 ] && [ "$hooks" = "$builds" ]; then
  pass=$((pass + 1))
else
  fail=$((fail + 1))
  echo "FAIL: .goreleaser.yaml has $builds builds and $hooks check hooks"
fi

echo "check-build-info: $pass passed, $fail failed"
[ "$fail" = 0 ]

#!/usr/bin/env bash
# next-version.sh against throwaway repositories: a Release-As line must set the first version when no tag exists.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="${NEXT_VERSION:-$here/next-version.sh}"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

# A clone of an empty-tag origin whose master holds the commit messages given, oldest first.
repo() {
  local dir="$work/$1"
  shift
  git init --quiet --bare "$dir.git"
  git clone --quiet "$dir.git" "$dir" 2> /dev/null
  git -C "$dir" checkout --quiet -b master
  for msg in "$@"; do
    git -C "$dir" -c user.name=t -c user.email=t@example.com commit --quiet --allow-empty -m "$msg"
  done
  git -C "$dir" push --quiet origin master 2> /dev/null
  echo "$dir"
}

# check NAME REPO WANT_EXIT WANT_OUT [ARGS...]
check() {
  local name="$1" dir="$2" want_rc="$3" want_out="$4" out rc=0
  shift 4
  out=$(cd "$dir" && "$script" "$@" 2> "$work/err") || rc=$?
  if [ "$rc" = "$want_rc" ] && [ "$out" = "$want_out" ]; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL $name: exit $rc (want $want_rc), stdout '$out' (want '$want_out')" >&2
    sed 's/^/  /' "$work/err" >&2
  fi
}

r=$(repo footer "feat: first" $'chore: start\n\nRelease-As: v0.34.0')
check "no tag, a Release-As footer sets the first version" "$r" 0 v0.34.0

r=$(repo footer-first "feat: first" $'chore: start\n\nRelease-As: v0.34.0')
check "no tag, the footer wins over --first" "$r" 0 v0.34.0 --first 0.1.0

r=$(repo highest $'feat: a\n\nRelease-As: v0.2.0' $'fix: b\n\nRelease-As: v0.9.0' $'fix: c\n\nrelease-as: v0.5.0')
check "no tag, the highest footer wins" "$r" 0 v0.9.0

r=$(repo bad "feat: first" $'chore: start\n\nRelease-As: 0.34.0')
check "no tag, a footer that is not a tag is refused" "$r" 2 ""

r=$(repo plain "feat: first" "fix: second")
check "no tag and no footer still asks for --first" "$r" 2 ""
check "no tag and no footer uses --first" "$r" 0 v0.1.0 --first 0.1.0

r=$(repo other $'feat: first\n\nRelease-As: golang/v0.5.0')
check "no tag, a footer of another prefix is ignored" "$r" 2 ""

r=$(repo tagged "feat: first" $'chore: start\n\nRelease-As: v0.34.0')
git -C "$r" tag -a v0.1.0 -m v0.1.0 HEAD~1
git -C "$r" push --quiet origin v0.1.0 2> /dev/null
check "a tag exists, a footer above it counts" "$r" 0 v0.34.0

echo "next-version: $pass passed, $fail failed"
[ "$fail" -eq 0 ]

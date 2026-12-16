#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="${RELEASE_TAG:-$here/release-tag.sh}"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

# The fakes answer only the call the script must make, so a dropped flag fails every case that expects success.
fake_next() {
  {
    echo '#!/usr/bin/env bash'
    echo '[ "$*" = "--at abc123 --push" ] || { echo "next-version called with $*" >&2; exit 9; }'
    echo "$1"
  } > "$work/next"
  chmod +x "$work/next"
}

fake_gh() {
  {
    echo '#!/usr/bin/env bash'
    echo 'want="release view v1.3.0 --json assets --jq .assets[].name"'
    echo '[ "$*" = "$want" ] || { echo "gh called with $*" >&2; exit 9; }'
    echo "$1"
  } > "$work/gh"
  chmod +x "$work/gh"
}

fake_git() {
  {
    echo '#!/usr/bin/env bash'
    echo '[ "$*" = "merge-base --is-ancestor HEAD origin/master" ] || { echo "git called with $*" >&2; exit 9; }'
    echo "$1"
  } > "$work/git"
  chmod +x "$work/git"
}

# An optional fifth argument is text the error must carry, so a message that sends the operator astray fails.
check() {
  local name=$1 ref=$2 want_out=$3 want_rc=$4 want_err=${5:-} out rc=0
  out=$(EVENT_NAME=push REF_NAME="$ref" SHA=abc123 NEXT_VERSION="$work/next" GH="$work/gh" GIT="$work/git" \
    "$script" 2> "$work/err") || rc=$?
  [ "$rc" = 0 ] || rc=1
  local err_ok=yes
  [ -z "$want_err" ] || grep -qF -- "$want_err" "$work/err" || err_ok=no
  if [ "$out" = "$want_out" ] && [ "$rc" = "$want_rc" ] && [ "$err_ok" = yes ]; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL: $name (got '$out', exit $rc, stderr: $(cat "$work/err"))"
  fi
}

released='printf "machinator_1.3.0_%s\\n" linux_amd64.tar.gz linux_arm64.tar.gz darwin_arm64.tar.gz checksums.txt'
partial='printf "machinator_1.3.0_%s\\n" linux_amd64.tar.gz checksums.txt'
unreleased='echo "release not found" >&2; exit 1'
fake_gh "$unreleased"
fake_git 'exit 0'

fake_next 'echo v1.3.0'
check "a feature merge builds the new tag" master "build v1.3.0" 0

fake_next 'exit 3'
check "a merge of only chores is skipped" master skip 0

fake_next 'echo v1.3.0; exit 3'
check "a re-run whose tag has no release builds it" master "build v1.3.0" 0

fake_gh "$released"
check "a re-run whose tag is released is skipped" master skip 0

fake_gh "$partial"
check "a re-run whose release failed partway fails" master "" 1 "missing assets"

fake_next 'echo v1.3.0; exit 3'
fake_gh 'echo "HTTP 502" >&2; exit 1'
check "a failed release lookup fails" master "" 1

fake_gh "$unreleased"
fake_next 'exit 1'
check "next-version exit 1 fails" master "" 1

fake_next 'echo v1.3.0; exit 2'
check "next-version exit 2 fails" master "" 1

fake_next 'echo oops'
check "a tag that is not vX.Y.Z fails" master "" 1

fake_git 'exit 1'
check "a tag push off master fails" v1.3.0 "" 1

fake_git 'exit 0'
check "a tag push on master builds" v1.3.0 "build v1.3.0" 0

fake_gh "$released"
check "a released tag push fails" v1.3.0 "" 1 "released already"

fake_gh "$partial"
check "a partly released tag push fails" v1.3.0 "" 1 "missing assets"

fake_gh "$unreleased"
check "a branch that is not master fails" topic "" 1

echo "release-tag: $pass passed, $fail failed"
[ "$fail" = 0 ]

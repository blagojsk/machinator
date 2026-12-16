#!/usr/bin/env bash
# What release.yml does for this push, on stdout: `build <tag>` or `skip`; any failure exits non-zero.
#   EVENT_NAME  github.event_name; REF_NAME  the branch or tag pushed; SHA  the pushed commit.
# A push to master tags the commit through next-version.sh (exit 3 means nothing new to tag); a hand-pushed tag
# must be on master and not yet released. NEXT_VERSION, GH and GIT are replaced by the test.
set -euo pipefail

next="${NEXT_VERSION:-standards/scripts/next-version.sh}"
gh="${GH:-gh}"
git="${GIT:-git}"
tagre='^v[0-9]+\.[0-9]+\.[0-9]+$'

fail() {
  echo "::error::$1" >&2
  exit 1
}

# Sets is_released to yes, no or partial: a release counts only with every asset the release spec names attached
# (the three archives and the checksums), since goreleaser uploads them one by one. A lookup that fails for any
# reason but a missing release fails the run.
# Not a command substitution: a fail inside one would end only its subshell.
released() {
  local out rc=0 v="${1#v}" asset
  out=$("$gh" release view "$1" --json assets --jq '.assets[].name' 2>&1) || rc=$?
  if [ "$rc" = 0 ]; then
    is_released=yes
    for asset in linux_amd64.tar.gz linux_arm64.tar.gz darwin_arm64.tar.gz checksums.txt; do
      grep -qxF "machinator_${v}_${asset}" <<< "$out" || is_released=partial
    done
  elif [[ "$out" == *"release not found"* ]]; then
    is_released=no
  else
    fail "Could not look up the release of $1: $out"
  fi
}

case "${EVENT_NAME:?}" in
  push) ;;
  *) fail "Unexpected event ${EVENT_NAME}." ;;
esac
ref="${REF_NAME:?}"

if [ "$ref" = master ]; then
  rc=0
  out=$("$next" --at "${SHA:?}" --push) || rc=$?
  case "$rc" in
    0)
      [[ "$out" =~ $tagre ]] || fail "next-version.sh printed '$out', not a vX.Y.Z tag."
      echo "build $out"
      ;;
    3)
      if [ -z "$out" ]; then
        echo skip
      elif [[ ! "$out" =~ $tagre ]]; then
        fail "next-version.sh printed '$out', not a vX.Y.Z tag."
      else
        released "$out"
        case "$is_released" in
          yes) echo skip ;;
          no) echo "build $out" ;;
          *) fail "$out has a release missing assets: an earlier run failed partway. Finish or delete it." ;;
        esac
      fi
      ;;
    *) fail "next-version.sh failed with exit $rc." ;;
  esac
  exit 0
fi

[[ "$ref" =~ $tagre ]] || fail "$ref is neither master nor a vX.Y.Z tag."
"$git" merge-base --is-ancestor HEAD origin/master \
  || fail "$ref is not on master. Merge first, then tag the merge commit."
released "$ref"
case "$is_released" in
  yes) fail "$ref is released already. A release is immutable: tag a new version." ;;
  partial) fail "$ref has a release missing assets: an earlier run failed partway. Finish or delete it." ;;
esac
echo "build $ref"

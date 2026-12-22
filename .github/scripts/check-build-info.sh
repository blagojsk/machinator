#!/usr/bin/env bash
# Fails unless a built binary's `go version -m` shows the tag, the tag's commit, a clean tree and -trimpath.
#   check-build-info.sh <binary> <tag>
# Run in the checkout the binary was built from; goreleaser runs it on every build, before anything is published.
set -euo pipefail

binary=${1:?usage: check-build-info.sh <binary> <tag>}
tag=${2:?usage: check-build-info.sh <binary> <tag>}

fail() {
  echo "check-build-info: $binary: $1" >&2
  exit 1
}

commit=$(git rev-parse --verify --quiet "refs/tags/${tag}^{commit}") || fail "no tag $tag in this checkout"
info=$(go version -m "$binary")

# The fourth tab-separated field is the value of a `mod` line, the third of a `build` line.
path=$(awk -F'\t' '$2 == "mod" { print $3 }' <<< "$info")
version=$(awk -F'\t' '$2 == "mod" { print $4 }' <<< "$info")
setting() { awk -F'\t' -v key="$1=" '$2 == "build" && index($3, key) == 1 { print substr($3, length(key) + 1) }' \
  <<< "$info"; }

if [ "$version" != "$tag" ]; then
  major=${tag#v}
  major=${major%%.*}
  if [[ "$major" =~ ^[0-9]+$ ]] && [ "$major" -ge 2 ] && [[ "$path" != */v"$major" ]]; then
    fail "version $version, not $tag: Go does not stamp a v$major tag on module path $path without /v$major;\
 move the module path first (a go.mod change)"
  fi
  fail "version ${version:-none}, not $tag"
fi
revision=$(setting vcs.revision)
[ "$revision" = "$commit" ] || fail "vcs.revision ${revision:-none}, not $tag's commit $commit"
modified=$(setting vcs.modified)
[ "$modified" = false ] || fail "vcs.modified=${modified:-none}, not false"
[ "$(setting -trimpath)" = true ] || fail "built without -trimpath"

#!/usr/bin/env bash
# Fails when merging this commit would release a major version that go.mod's module path does not carry: Go stamps no
# v2 tag on a path without /v2, so check-build-info.sh refuses the build, after the tag is pushed.
#   check-module-path.sh [tag]    # without one, the tag next-version.sh answers for HEAD, from origin's tags
# NEXT_VERSION is replaced by the test.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
next="${NEXT_VERSION:-$here/../../standards/scripts/next-version.sh}"
tag=${1:-}
if [ -z "$tag" ]; then
  rc=0
  tag=$("$next" --at "$(git rev-parse HEAD)") || rc=$?
  # Exit 3 is a commit that releases nothing, or one released already, whose tag it prints.
  if [ "$rc" != 0 ] && [ "$rc" != 3 ]; then
    echo "check-module-path: could not run: the next version needs master and the version tags of origin" >&2
    exit 1
  fi
  [ -n "$tag" ] || exit 0
fi
[[ "$tag" =~ ^v([0-9]+)\.[0-9]+\.[0-9]+$ ]] || { echo "check-module-path: $tag is no version tag" >&2; exit 1; }
major=${BASH_REMATCH[1]}
path=$(awk '$1 == "module" { print $2; exit }' go.mod)
suffix=$([[ "$path" =~ /v([0-9]+)$ ]] && echo "${BASH_REMATCH[1]}" || true)
want=
ends="without a /vN"
if [ "$major" -ge 2 ]; then
  want=$major
  ends="that ends in /v$major"
fi
if [ "$suffix" != "$want" ]; then
  echo "check-module-path: $tag needs a module path $ends, not $path" >&2
  exit 1
fi

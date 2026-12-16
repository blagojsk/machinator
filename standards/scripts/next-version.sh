#!/usr/bin/env bash
# The next version of the repository in the current directory, from the conventional commits on origin/master since
# its newest version tag; with --push, tags the commit with it and pushes the tag.
#
#   v="standards/scripts/next-version.sh"
#   "$v"                      # prints e.g. v1.4.0
#   "$v" --push               # tags origin/master v1.4.0 and pushes the tag
#   "$v" --at "$sha" --push   # the same for a commit on origin/master instead of its tip
#   "$v" --at "$sha"          # a commit off origin/master: the version a merge of it would cut (a preview)
#   "$v" --prefix golang/v    # a Go library whose module lives in golang/
#   "$v" --prefix golang/v --path golang  # count only the commits that touch golang/ (repeatable)
#   "$v" --first 0.1.0        # the repository has no version tag yet
#   "$v" --as 2.0.0           # use 2.0.0 instead of the computed version (it must exceed the latest tag)
#   "$v" --v0-breaking-minor  # under 1.0.0 a breaking change bumps the minor
#
# A `Release-As: <tag>` line (the whole tag, e.g. `Release-As: v2.0.0` or `Release-As: golang/v0.5.0`; the key is
# case-insensitive, blanks around it are allowed) in the body of a counted commit sets the version (the highest if
# several), even when every counted commit is a type that ships nothing; --as overrides it. The value is trimmed and
# must be a tag, else exit 2 (with --as it is warned and skipped, so --as can always unblock a release); a tag of
# another prefix is ignored (warned if no tag has that prefix). One not above the latest tag is ignored with a
# warning. --as releases even a range that calls for nothing.
# With no version tag yet, a Release-As line in any commit of the history gives the first version, and --first is not
# needed; without one, --first is.
# With --at and no --push, the commit may be off origin/master: the commits since the newest tag on origin/master
# that it holds are counted, which previews what its merge would release. --push still wants it on origin/master.
# Exit 3 with nothing on stdout: nothing to release. Exit 3 with a tag on stdout: the commit is released already,
# in that tag (its own, else the oldest later one that contains it).
# A breaking change (a `!` after the type, or a BREAKING CHANGE footer) is a major bump, a feat a minor one, a fix,
# perf or refactor a patch. Only ci, docs, chore, test, style or build commits exit 3: there is nothing to release.
# Those types ship nothing a user gets, so a `!` or a footer on one of them bumps nothing.
# With --path, only the commits that touch that path count, so one language of a mixed repository is versioned alone.
set -euo pipefail

prefix=v
push=false
first=""
as=""
at=""
semver='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
tagre='^([a-z0-9][a-z0-9._-]*/)*v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
v0_breaking_minor=false
paths=()
bad_usage() {
  echo "usage: next-version.sh [--prefix v|golang/v] [--first X.Y.Z] [--as X.Y.Z]" >&2
  echo "                       [--at COMMIT] [--path DIR]... [--v0-breaking-minor] [--push]" >&2
  exit 2
}
while [ $# -gt 0 ]; do
  case "$1" in
    --prefix) [ $# -ge 2 ] || bad_usage; prefix="$2"; shift 2 ;;
    --first) [ $# -ge 2 ] || bad_usage; first="$2"; shift 2 ;;
    --as) [ $# -ge 2 ] || bad_usage; as="$2"; shift 2 ;;
    --at) [ $# -ge 2 ] || bad_usage; at="$2"; shift 2 ;;
    --path) [ $# -ge 2 ] || bad_usage; paths+=("$2"); shift 2 ;;
    --push) push=true; shift ;;
    --v0-breaking-minor) v0_breaking_minor=true; shift ;;
    *) bad_usage ;;
  esac
done
[ -z "$as" ] || [[ "$as" =~ $semver ]] || { echo "--as wants X.Y.Z, got '$as'." >&2; exit 2; }

git fetch --quiet --tags origin master
head=$(git rev-parse origin/master)
base_ref="$head"
offmaster=false
if [ -n "$at" ]; then
  target=$(git rev-parse --verify --quiet "${at}^{commit}") || { echo "--at ${at} is not a commit." >&2; exit 2; }
  if ! git merge-base --is-ancestor "$target" "$head"; then
    [ "$push" = false ] || { echo "--at ${at} is not on origin/master." >&2; exit 2; }
    offmaster=true
  fi
  base_ref="$target"
  [ "$offmaster" = false ] || base_ref="$head"
  head="$target"
fi
released=$(git tag --points-at "$head" --sort=version:refname --list "${prefix}[0-9]*" | sed -n 1p)
[ -n "$released" ] \
  || released=$(git tag --contains "$head" --sort=version:refname --list "${prefix}[0-9]*" | sed -n 1p)
if [ -n "$released" ]; then
  echo "${head} is released already in ${released}." >&2
  echo "$released"
  exit 3
fi
key() {
  local a b c
  IFS=. read -r a b c <<< "$1"
  printf '%09d%09d%09d' "$((10#$a))" "$((10#$b))" "$((10#$c))"
}
ra=""
malformed=""
# Folds the Release-As lines of one commit into $ra (the highest valid one) and $malformed. With no tag yet there is
# no latest tag to stay above.
collect_release_as() {
  while IFS= read -r line; do
    line="${line#"${line%%[![:space:]]*}"}"
    line="${line%"${line##*[![:space:]]}"}"
    if ! [[ "$line" =~ $tagre ]]; then
      if [ -n "$as" ]; then
        echo "Release-As ${line} is not a tag; ignored (--as)." >&2
      else
        malformed="${malformed}Release-As ${line} is not a tag such as ${prefix}X.Y.Z."$'\n'
      fi
      continue
    fi
    own="${line%v*}v"
    if [ "$own" != "$prefix" ]; then
      [ -n "$(git tag --list "${own}[0-9]*")" ] \
        || echo "Release-As ${line}: no tag has prefix ${own}; ignored." >&2
      continue
    fi
    line="${line#"$prefix"}"
    if [ -n "$last" ] && ! [[ "$(key "$line")" > "$(key "${last#"$prefix"}")" ]]; then
      echo "Release-As ${prefix}${line} is not above ${last}; ignored." >&2
      continue
    fi
    if [ -z "$ra" ] || [[ "$(key "$line")" > "$(key "$ra")" ]]; then ra="$line"; fi
  done < <(git log -1 --format='%B' "$1" | { grep -iE '^[[:space:]]*release-as[[:space:]]*:' || true; } \
    | sed -E 's/^[^:]*://')
}
computed=""
last=$(git describe --tags --abbrev=0 --match "${prefix}[0-9]*" "$base_ref" 2>/dev/null || true)

if [ -z "$last" ]; then
  pathspec=()
  [ ${#paths[@]} -eq 0 ] || pathspec=(-- "${paths[@]}")
  for c in $(git rev-list "$head" ${pathspec[@]+"${pathspec[@]}"}); do
    collect_release_as "$c"
  done
  [ -z "$malformed" ] || { printf '%s' "$malformed" >&2; exit 2; }
  if [ -n "$ra" ]; then
    echo "No ${prefix}* tag yet; using ${prefix}${ra} (Release-As)." >&2
    next="$ra"
  else
    [[ "$first" =~ $semver ]] || { echo "No ${prefix}* tag yet: pass --first X.Y.Z." >&2; exit 2; }
    next="$first"
  fi
else
  bump="none"
  rank() { case "$1" in major) echo 3 ;; minor) echo 2 ;; patch) echo 1 ;; *) echo 0 ;; esac; }
  pathspec=()
  [ ${#paths[@]} -eq 0 ] || pathspec=(-- "${paths[@]}")
  scope=""
  [ ${#paths[@]} -eq 0 ] || scope=" under ${paths[*]}"
  for c in $(git rev-list "${last}..${head}" ${pathspec[@]+"${pathspec[@]}"}); do
    collect_release_as "$c"
    subject=$(git log -1 --format='%s' "$c")
    [[ "$subject" =~ ^(ci|docs|chore|test|style|build)(\([^\)]*\))?!?: ]] && continue
    this="none"
    if [[ "$subject" =~ ^[a-z]+(\([^\)]*\))?!: ]] \
       || git log -1 --format='%B' "$c" | grep -Eq '^BREAKING[ -]CHANGE:'; then
      this="major"
    elif [[ "$subject" =~ ^feat(\([^\)]*\))?: ]]; then
      this="minor"
    elif [[ "$subject" =~ ^(fix|perf|refactor)(\([^\)]*\))?: ]]; then
      this="patch"
    fi
    [ "$(rank "$this")" -le "$(rank "$bump")" ] || bump="$this"
  done
  [ -z "$malformed" ] || { printf '%s' "$malformed" >&2; exit 2; }
  if [ "$bump" = none ] && [ -z "$ra" ] && [ -z "$as" ]; then
    echo "Nothing to release since ${last}${scope}: only ci, docs, chore, test, style or build commits." >&2
    exit 3
  fi
  IFS=. read -r major minor patch <<< "${last#"$prefix"}"
  if [ "$bump" = major ] && [ "$major" -eq 0 ] && [ "$v0_breaking_minor" = true ]; then
    bump="minor"
  fi
  case "$bump" in
    major) major=$((major + 1)); minor=0; patch=0 ;;
    minor) minor=$((minor + 1)); patch=0 ;;
    patch) patch=$((patch + 1)) ;;
  esac
  computed="no release"
  [ "$bump" = none ] || computed="${prefix}${major}.${minor}.${patch}"
  next="${major}.${minor}.${patch}"
  if [ -n "$ra" ]; then
    echo "Computed ${computed}; using ${prefix}${ra} (Release-As)." >&2
    next="$ra"
    computed=""
  fi
fi

if [ -n "$as" ]; then
  if [ -n "$last" ]; then
    [[ "$(key "$as")" > "$(key "${last#"$prefix"}")" ]] \
      || { echo "--as ${as} is not greater than the latest tag ${last}." >&2; exit 2; }
  fi
  echo "Computed ${computed:-${prefix}${next}}; using ${prefix}${as} (--as)." >&2
  next="$as"
fi

tag="${prefix}${next}"
if [ "$push" = true ]; then
  git tag -a "$tag" -m "$tag" "$head"
  if ! git push origin "refs/tags/${tag}"; then
    git tag -d "$tag" > /dev/null
    echo "Pushing ${tag} failed; the local tag is deleted, so a retry starts clean." >&2
    exit 1
  fi
  echo "Pushed ${tag} at ${head}." >&2
fi
echo "$tag"

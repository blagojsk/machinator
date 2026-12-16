#!/usr/bin/env bash
# Usage: pr-merge.sh [--dry-run] <owner/repo> <pr> <sha> — the pull request's merge commit (what `gh pr merge --merge
# --match-head-commit <sha> --delete-branch` makes), with git and REST only, for where GitHub's GraphQL is unavailable.
#
# Refuses unless the pull request is open (a draft is accepted: REST cannot mark one ready, so `greenlit`, which holds
# only when everything `pr-record.sh ready` requires holds and a green light follows, stands in for the ready mark), its
# base is the repository's default branch, its head is <sha> and
# `pr-record.sh greenlit` shows an approver's green light for <sha>. In a fresh clone it merges <sha> into the base with
# --no-ff (message "Merge pull request #<pr> from <owner/repo-owner>/<head>", a blank line, the title), pushes the base
# without force (a base that moved is refused: merge it into the branch and gate again), deletes the head branch and, if
# GitHub has not marked the pull request merged within a few seconds, closes it with a comment naming the merge commit.
# --dry-run makes every check and the merge in the clone and pushes nothing. PR_MERGE_REMOTE overrides the clone URL
# (default: this directory's origin when it names <owner/repo>, else https://github.com/<owner/repo>.git). GH overrides
# the gh binary.
set -euo pipefail

GH=${GH:-gh}
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

die() { echo "pr-merge: $1" >&2; exit "${2:-1}"; }
usage() { echo "usage: pr-merge.sh [--dry-run] <owner/repo> <pr> <sha>" >&2; exit 64; }

dry=0
if [ "${1:-}" = --dry-run ]; then dry=1; shift; fi
[ "$#" -eq 3 ] || usage
repo=$1 pr=$2 sha=$3
[[ "$repo" =~ ^[^/[:space:]]+/[^/[:space:]]+$ ]] || die "bad repository '$repo' (want owner/repo)" 64
[[ "$pr" =~ ^[0-9]+$ ]] || die "bad pull request number '$pr'" 64
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "bad sha '$sha' (want the full 40-character head commit)" 64

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

gh_read() {
  local i out
  for i in 1 2 3; do
    if out=$("$GH" "$@"); then
      [ -z "$out" ] || printf '%s\n' "$out"
      return 0
    fi
    [ "$i" = 3 ] || sleep 2
  done
  return 1
}
field() { gh_read api "repos/$repo/pulls/$pr" --jq "$1" || die "could not read the pull request"; }

state=$(field .state)
[ "$state" = open ] || die "pull request #$pr is $state, not open"
base=$(field .base.ref)
def=$(gh_read api "repos/$repo" --jq .default_branch) || die "could not read the default branch of $repo"
[ "$base" = "$def" ] || die "pull request #$pr targets $base, not the default branch $def"
head=$(field .head.ref)
tip=$(field .head.sha)
[ "$tip" = "$sha" ] || die "the head of pull request #$pr is $tip, not $sha"
title=$(field .title)
[ "$(field .draft)" != true ] || echo "pr-merge: pull request #$pr is still a draft; REST cannot mark it ready, so \
the recorded green light stands in for that" >&2

"$here/pr-record.sh" "$repo" "$pr" greenlit "$sha" > /dev/null || die "greenlit refused $sha"

remote=${PR_MERGE_REMOTE:-}
if [ -z "$remote" ]; then
  origin=$(git remote get-url origin 2> /dev/null || true)
  case "$origin" in
    *[:/]"$repo" | *[:/]"$repo.git") remote=$origin ;;
    *) remote="https://github.com/$repo.git" ;;
  esac
fi

clone="$work/clone"
git init -q "$clone"
git -C "$clone" remote add origin "$remote"
git -C "$clone" fetch -q origin "+refs/heads/$base:refs/remotes/origin/$base" \
  "+refs/heads/$head:refs/remotes/origin/$head" || die "could not fetch $base and $head from $remote"
[ "$(git -C "$clone" rev-parse "origin/$head")" = "$sha" ] \
  || die "origin/$head is not $sha; the branch moved, so gate it again"
git -C "$clone" checkout -q -b merge-work "origin/$base"
message="Merge pull request #$pr from ${repo%%/*}/$head"
git -C "$clone" merge -q --no-ff -m "$message" -m "$title" "$sha" > /dev/null \
  || die "$sha does not merge cleanly into $base; merge $base into the branch and gate again"
merge=$(git -C "$clone" rev-parse HEAD)

if [ "$dry" = 1 ]; then
  echo "pr-merge: dry run, nothing pushed"
  echo "would push $merge to $base (parents $(git -C "$clone" rev-parse "$merge^1" "$merge^2" | paste -sd' ' -))"
  echo "would delete the branch $head"
  exit 0
fi

git -C "$clone" push -q origin "HEAD:refs/heads/$base" 2> "$work/push.err" \
  || die "the push to $base was refused ($(tr '\n' ' ' < "$work/push.err")); $base probably moved: merge it into \
the branch and gate again; nothing was forced"
rc=0
git -C "$clone" push -q origin --force-with-lease="refs/heads/$head:$sha" --delete "$head" 2> /dev/null \
  || { echo "pr-merge: merged, but could not delete the branch $head on origin; delete it by hand" >&2; rc=1; }

merged=""
for _ in 1 2 3 4 5; do
  merged=$(gh_read api "repos/$repo/pulls/$pr" --jq .merged) || merged=""
  [ "$merged" != true ] || break
  sleep 1
done
if [ "$merged" != true ]; then
  "$GH" api -X PATCH "repos/$repo/pulls/$pr" -f state=closed > /dev/null || die "merged as $merge, but could not close \
the pull request"
  "$GH" api "repos/$repo/issues/$pr/comments" -f body="Merged as $merge into $base; GitHub did not mark this pull \
request merged, so it was closed." > /dev/null || die "merged as $merge and closed, but could not post the comment"
  echo "pr-merge: GitHub did not mark the pull request merged; closed it with a comment" >&2
fi
echo "$merge"
exit "$rc"

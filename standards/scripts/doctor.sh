#!/usr/bin/env bash
# Usage: doctor.sh [repo-root] — reports the checkout and its worktrees; changes nothing.
set -euo pipefail

common=$(git rev-parse --path-format=absolute --git-common-dir 2> /dev/null || true)
root=${1:-}
[ -n "$root" ] || [ -z "$common" ] || root=$(dirname "$common")
[ -n "$root" ] && [ -d "$root" ] || { echo "usage: doctor.sh [repo-root]" >&2; exit 64; }
d=$(cd "$root" && pwd)
export GIT_TERMINAL_PROMPT=0

count() { wc -l | tr -d ' '; }
lines() { if [ -n "$1" ]; then printf '%s\n' "$1" | count; else echo 0; fi; }

checkout() {
  echo "== $(basename "$d") =="
  if ! git -C "$d" rev-parse --git-dir > /dev/null 2>&1; then
    echo "  checkout: broken (not a git repository)"
    return
  fi

  local branch behind st w wbranch wsha wst wdirty pushed
  branch=$(git -C "$d" symbolic-ref --short -q HEAD 2> /dev/null || echo "(detached)")
  if ! git -C "$d" fetch -q origin 2> /dev/null; then echo "  fetch failed: remote state may be stale"; fi
  if git -C "$d" rev-parse --verify -q origin/master > /dev/null; then
    behind=$(git -C "$d" rev-list --count HEAD..origin/master 2> /dev/null || echo "?")
  else
    behind="n/a (no origin/master)"
  fi
  if st=$(git -C "$d" status --porcelain -- . ':(exclude).claude/worktrees' 2> /dev/null); then
    echo "  checkout: branch=$branch behind-origin/master=$behind dirty=$(lines "$st")"
  else
    echo "  checkout: broken (git status failed)"
  fi

  for w in "$d"/.claude/worktrees/*/; do
    [ -e "$w" ] || continue
    w=${w%/}
    if [ ! -e "$w/.git" ]; then echo "  worktree $(basename "$w"): not a git worktree"; continue; fi
    wbranch=$(git -C "$w" symbolic-ref --short -q HEAD 2> /dev/null || echo "(detached)")
    wsha=$(git -C "$w" rev-parse --short HEAD 2> /dev/null || echo "?")
    if ! wst=$(git -C "$w" status --porcelain 2> /dev/null); then
      echo "  worktree $(basename "$w"): broken (git status failed)"
      continue
    fi
    wdirty=$(lines "$wst")
    if [ -n "$(git -C "$w" branch -r --contains HEAD 2> /dev/null)" ]; then pushed=yes; else pushed=NO; fi
    echo "  worktree $(basename "$w"): branch=$wbranch sha=$wsha dirty=$wdirty on-a-remote-branch=$pushed"
  done
}

checkout
exit 0

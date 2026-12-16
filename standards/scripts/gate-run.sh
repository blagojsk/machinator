#!/usr/bin/env bash
# Usage: gate-run.sh <repo-dir> <branch> [--keep] [--quick] [--pr <n>] — runs the repo's gate on origin/<branch> in a
# fresh worktree; --quick runs only its quick part (for a branch it alone gates, .claude/rules/gates.md), never under
# the lock; with --pr it records the result on that pull request through pr-record.sh.
set -euo pipefail

NL=$'\n'
usage() { echo "usage: gate-run.sh <repo-dir> <branch> [--keep] [--quick] [--pr <n>]" >&2; exit 64; }

keep=false
quick=false
prnum=""
pos=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --keep) keep=true ;;
    --quick) quick=true ;;
    --pr)
      [ "$#" -ge 2 ] && [[ "$2" =~ ^[0-9]+$ ]] || usage
      prnum=$2
      shift
      ;;
    -*) usage ;;
    *) pos+=("$1") ;;
  esac
  shift
done
[ "${#pos[@]}" -eq 2 ] || usage

repo=$(git -C "${pos[0]}" rev-parse --show-toplevel 2>/dev/null) \
  || { echo "gate-run: ${pos[0]} is not a git repository" >&2; exit 1; }
branch=${pos[1]}
name=$(basename "$repo")

git -C "$repo" fetch --quiet origin || { echo "gate-run: git fetch origin failed in $repo" >&2; exit 1; }
full=$(git -C "$repo" rev-parse --verify --quiet "origin/${branch}^{commit}") \
  || { echo "gate-run: origin/$branch does not exist" >&2; exit 1; }
sha=$(git -C "$repo" rev-parse --short "$full")

if [ "$branch" != master ] && ! git -C "$repo" merge-base --is-ancestor origin/master "$full"; then
  echo "gate-run: origin/master is not merged into origin/$branch; merge master first" >&2
  exit 1
fi

wt="$repo/.claude/worktrees/gate-$sha"
[ ! -e "$wt" ] || { echo "gate-run: $wt exists (a gate may be running there); not touching it" >&2; exit 1; }
git -C "$repo" worktree add --quiet --detach "$wt" "$full" \
  || { echo "gate-run: could not create worktree $wt" >&2; exit 1; }

cleanup() {
  if [ "$keep" = true ]; then
    echo "gate-run: kept worktree $wt" >&2
  else
    git -C "$repo" worktree remove --force "$wt" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP

if [ -x "$wt/gate.sh" ]; then
  cmd=(./gate.sh)
  gatefile=$wt/gate.sh
elif [ -f "$wt/Makefile" ] && grep -Eq '^check:' "$wt/Makefile"; then
  cmd=(make check)
  gatefile=$wt/Makefile
else
  echo "gate-run: no gate (no executable gate.sh, no check target in Makefile) on origin/$branch" >&2
  exit 1
fi

if [ "$quick" = true ]; then
  if [ -x "$wt/gate.sh" ]; then
    cmd=(./gate.sh --quick)
  elif grep -Eq '^quick:' "$wt/Makefile"; then
    cmd=(make quick)
  else
    echo "gate-run: no quick part (no quick target in Makefile) on origin/$branch" >&2
    exit 1
  fi
fi

if command -v shasum > /dev/null 2>&1; then hasher=(shasum -a 256); else hasher=(sha256sum); fi

lock="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/gate-lock.sh"
# A gate that takes the lock itself for its heavy part must not queue for its quick part. A "#" inside quotes before
# the call makes it wrap: the quick part then waits for the lock, which cannot deadlock.
calls_lock() {
  awk '{ sub(/[[:space:]]#.*$/, "") } $0 !~ /^[[:space:]]*#/ && /gate-lock\.sh/ { f = 1 } END { exit !f }' "$1"
}
if [ "$quick" = true ] || calls_lock "$gatefile"; then wrap=(); else wrap=("$lock"); fi
start=$(date +%s)
if (cd "$wt" && mkdir -p logs && ${wrap[@]+"${wrap[@]}"} "${cmd[@]}" > logs/check.log 2>&1); then rc=0; else rc=$?; fi
secs=$(( $(date +%s) - start ))

logdir=${GATE_LOG_DIR:-$HOME/.local/state/gate/gate-logs}
mkdir -p "$logdir"
# A second run in the same second waits for the next one, so the names sort in the order the runs ended.
dest="$logdir/$name-$sha-$(date -u +%Y%m%dT%H%M%SZ).log"
while [ -e "$dest" ]; do
  sleep 1
  dest="$logdir/$name-$sha-$(date -u +%Y%m%dT%H%M%SZ).log"
done
cp "$wt/logs/check.log" "$dest" 2>/dev/null || : > "$dest"
hash=$("${hasher[@]}" "$dest" | cut -d' ' -f1)

qmark=""
qopt=()
if [ "$quick" = true ]; then qmark=" quick"; qopt=(--quick); fi
printf '%s %s %s exit=%s%s %ss log=%s sha256=%s\n' "$name" "$branch" "$sha" "$rc" "$qmark" "$secs" "$dest" "$hash"

if [ -n "$prnum" ]; then
  origin=$(git -C "$repo" remote get-url origin 2>/dev/null || true)
  slug=""
  case "$origin" in
    git@github.com:*) slug=${origin#git@github.com:} ;;
    https://github.com/*) slug=${origin#https://github.com/} ;;
    ssh://git@github.com/*) slug=${origin#ssh://git@github.com/} ;;
  esac
  slug=${slug%.git}
  if [[ "$slug" =~ ^[^/[:space:]]+/[^/[:space:]]+$ ]]; then
    note="Log: $(basename "$dest") sha256 $hash${NL}Recorded by gate-run.sh"
    recorder=${PR_RECORD:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/pr-record.sh}
    if ! "$recorder" "$slug" "$prnum" gate "$full" "$rc" "$secs" "$note" ${qopt[@]+"${qopt[@]}"} > /dev/null; then
      echo "gate-run: recording on pull request #$prnum failed; re-run:" >&2
      printf '  %q %q %q gate %q %q %q %q%s\n' "$recorder" "$slug" "$prnum" "$full" "$rc" "$secs" "$note" \
        "${qmark:+ --quick}" >&2
    fi
  else
    echo "gate-run: origin '$origin' is not a GitHub remote; nothing recorded on pull request #$prnum" >&2
  fi
fi
exit "$rc"

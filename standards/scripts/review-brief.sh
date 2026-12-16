#!/usr/bin/env bash
# Usage: review-brief.sh [--confirm <ids-file>] [--next-id <id>] <repo-dir> <base>..<head> [focus-file] — prints a
# brief for an independent read-only reviewer. REVIEW_WORDS sets the reviewer's word limit (default 400).
#   --confirm <ids-file>  the file lists the findings the change answers ("- [<id>] ..." lines); the reviewer gives a
#                         verdict on each, then reports any new findings
#   --next-id <id>        new findings take ids from <id> on (F7, F8, ...); the default is F1, F2, ...
set -euo pipefail

usage() {
  echo "usage: review-brief.sh [--confirm <ids-file>] [--next-id <id>] <repo-dir> <base>..<head> [focus-file]" >&2
  exit 64
}
confirm="" nextid="" args=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --confirm | --next-id)
      [ "$#" -ge 2 ] || usage
      if [ "$1" = --confirm ]; then confirm=$2; else nextid=$2; fi
      shift 2 ;;
    *) args+=("$1"); shift ;;
  esac
done
[ "${#args[@]}" -ge 2 ] && [ "${#args[@]}" -le 3 ] || usage
set -- "${args[@]}"
repo=$(cd "$1" && git rev-parse --show-toplevel 2> /dev/null) \
  || { echo "review-brief: $1 is not a git repository" >&2; exit 1; }
range=$2
head=${range##*..}
focus=${3:-}
words=${REVIEW_WORDS:-400}
[[ "$words" =~ ^[0-9]+$ ]] || { echo "review-brief: REVIEW_WORDS must be a number" >&2; exit 64; }
[[ "$range" == *..* ]] || { echo "review-brief: range must look like <base>..<head>" >&2; exit 64; }
for ref in "${range%%..*}" "${range##*..}"; do
  git -C "$repo" rev-parse --verify --quiet "${ref}^{commit}" > /dev/null \
    || { echo "review-brief: unknown revision '$ref' in $repo" >&2; exit 1; }
done
[ -z "$focus" ] || [ -r "$focus" ] || { echo "review-brief: cannot read focus file '$focus'" >&2; exit 64; }
[ -z "$nextid" ] || [[ "$nextid" =~ ^[A-Za-z0-9._-]+$ ]] \
  || { echo "review-brief: bad finding id '$nextid'" >&2; exit 64; }
ids=""
if [ -n "$confirm" ]; then
  [ -r "$confirm" ] || { echo "review-brief: cannot read ids file '$confirm'" >&2; exit 64; }
  ids=$(grep -Eo '^- \[[A-Za-z0-9._-]+\]' "$confirm" | sed 's/^- \[\(.*\)\]$/\1/' || true)
  [ -n "$ids" ] || { echo "review-brief: no '- [<id>] ...' line in '$confirm'" >&2; exit 64; }
fi
idform="F1, F2, ..."
if [ -n "$nextid" ]; then
  idform="from $nextid on"
  if [[ "$nextid" =~ ^(.*[^0-9])?([0-9]+)$ ]]; then
    pre=${BASH_REMATCH[1]} num=$((10#${BASH_REMATCH[2]}))
    idform="${pre}${num}, ${pre}$((num + 1)), ..."
  fi
fi

cat <<BRIEF
You are an independent code reviewer. Review one change in a git repository and report defects.

Read-only: edit, commit and push nothing. Do not run the project's gate or any command that writes to the repository.

Repository: $repo
Change under review: git -C $repo diff $range
Its commits: git -C $repo log --format='%h %s%n%b' $range

Read the repository's rules as they stand at the reviewed commit $head, not in the working tree: the checkout may
be on another branch. Read, with git, never from disk:
- git -C $repo show $head:CLAUDE.md
- every file listed by git -C $repo ls-tree -r --name-only $head .claude/rules/ (git -C $repo show $head:<path>)
- where the change touches a deploy or a release, also the matching file at $head among those listed by
  git -C $repo ls-tree -r --name-only $head standards/docs/ (deploy.md).
BRIEF
cat <<BRIEF

Check the change against these rules:
- Lines are at most 120 characters.
- Comments exist only for a non-obvious why (an invariant, a workaround); none restate the code or narrate steps.
- Commit messages are conventional commits (feat, fix, docs, ci, ...).
- No AI attribution anywhere: no Co-Authored-By for a tool, no "generated with" line, in commits, code or comments.
- No secrets, personal data, dumps or .env files are committed.
- New behaviour comes with a test that fails without it.
- The repository's own CLAUDE.md and the files in .claude/rules/ hold for every changed file.
- Every rule the change removes from a CLAUDE.md or a shared file is still said, as strictly, by a file in
  .claude/rules/, standards/docs/ or the repository's openspec specs; a removal with no such line is a finding.
Beyond the rules, look for correctness bugs, missed edge cases, security problems and broken contracts in the diff.
BRIEF
if [ -n "$focus" ]; then
  printf '\nPurpose and extra focus:\n'
  cat "$focus"
fi
if [ -n "$confirm" ]; then
  cat <<BRIEF

The change answers earlier findings, listed here verbatim:
$(cat "$confirm")

Output, in at most $words words: for each of these ids ($(printf '%s' "$ids" | paste -sd' ' -)), exactly one verdict
line, with no brackets:
- <id> fixed — <one line>
- <id> still open — <what is still wrong>
Then any NEW findings, one line each in exactly this form, or nothing more:
BRIEF
else
  cat <<BRIEF

Output, in at most $words words, either exactly:
No findings.
or one line per finding in exactly this form:
BRIEF
fi
cat <<BRIEF
- [<id>] <blocking|should-fix|nit> <file:line> — <defect>; failure: <scenario>; fix: <fix>
Severities: blocking — what ships would behave wrongly, lose or leak data, or break a rule; should-fix — a
defect with a concrete failure that does not block the change; nit — wording, naming or style, with no failure.
Use short ids ($idform). Report only defects you have confirmed by reading the code; no praise, no summary.
BRIEF

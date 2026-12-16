---
name: gate
description: Run a branch's local gate in a fresh worktree and record the result on its pull request.
disable-model-invocation: true
argument-hint: <branch> [--quick] [--pr <n>]
---
Arguments: $ARGUMENTS (branch, optional `--quick`, optional `--pr <n>`).
`S=$(git rev-parse --show-toplevel)/standards/scripts`, in the repository or the worktree the session works in. The
repository is the main checkout: `repo=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")`.

The full gate runs at a branch's milestone (its green-light ask, or after fixes that changed code), never per
commit; while working, run the quick part (`make quick`, `./gate.sh --quick`) instead.
A branch that changes nothing the heavy part runs, builds or reads, and reaches no screen (usually prose, `CLAUDE.md`,
rule files and workflows), is gated with `--quick`, at its milestone too (`.claude/rules/gates.md`).

1. Run in the background, since it may wait for the machine-wide gate lock, adding `--pr <n>` when a PR number is
   given (the script records the result on the PR):
   `"$S/gate-run.sh" "$repo" <branch> [--quick] [--pr <n>]`
2. Read its one result line. The exit code is the gate's own; a non-zero exit is a failed gate. On failure, read the
   log it names and report the failing step and its first error. If it printed "recording on pull request ... failed",
   re-run the command it shows.
3. Report the result line. A refusal (master not merged in, worktree exists, fetch failed) is not a gate result: say
   what refused and stop.

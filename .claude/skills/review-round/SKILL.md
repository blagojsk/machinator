---
name: review-round
description: Run the milestone review before a green light - a Fable review, validation, fixes, a confirm.
disable-model-invocation: true
argument-hint: <pr> [confirm <last-reviewed-sha>]
---
Arguments: $ARGUMENTS. The rule is `.claude/rules/gates.md`, "The review before the green light"; read it first.
`S=$(git rev-parse --show-toplevel)/standards/scripts`, in the repository or the worktree the session works in.
`repo=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")` is the main checkout and
`R=$(gh repo view --json nameWithOwner --jq .nameWithOwner)`.

**Review** (no `confirm` argument)
1. Run it once per branch, at its milestone (the green-light ask), never per commit or fix. The PR's head must have
   passed its gate with master merged in (`/gate`). Note the head SHA.
2. Write the change's purpose (the PR's `## Purpose` or the openspec change's summary) to a focus file, then
   `"$S/review-brief.sh" --next-id "$("$S/pr-record.sh" "$R" <pr> next-id)" "$repo" origin/master..<head>
   <focus-file> > <brief-file>`. The brief is the reviewer's whole prompt: add nothing around it, never the gate
   evidence, earlier findings or your conclusions.
3. Spawn one fresh agent with model `fable` (general-purpose, background) with the contents of the brief file as its
   whole prompt. One reviewer per branch.
4. Save its output verbatim as the findings file, never condensed or merged with your own findings (those go in a
   separate round recorded with `--reviewer orchestrator`), and run
   `"$S/pr-record.sh" "$R" <pr> round <head> <findings> --brief <brief-file> --reviewer <agent id>`.
   If it is refused for its form, ask the same reviewer to restate its findings in the brief's form; never edit them.
5. Validate every blocking and should-fix finding yourself against the code: confirmed or rejected with the line,
   test or reason, then `"$S/pr-record.sh" "$R" <pr> disposition <id> confirmed|rejected|deferred "<reason>"
   [fix-sha ...]`, or several at once with `dispositions <file>`. A deferral names its issue or openspec task in the
   reason. Nits need no disposition: list them for the owner. A fix only partly made is confirmed, and what is left
   goes in an orchestrator round as a new finding.
6. Fix every confirmed blocking and should-fix finding in one batch, delegated by the model table in
   `.claude/rules/core.md`, each behaviour bug with a test that fails without the fix. The fixer runs the
   quick gate (`make quick` or `./gate.sh --quick`). Record the new tip's gate before the confirm: `/gate <branch>
   --pr <n>` if the fixes changed code, `/gate <branch> --quick --pr <n>` if not. Record each fix with its SHAs.
7. A new openspec change before its code stops here: its open findings become tasks in the change.
8. If anything was fixed, check each fix against its finding yourself, then run the confirm below
   (`.claude/rules/gates.md`, step 5).

**Confirm** (`confirm <last-reviewed-sha>`, after a batch of fixes)
1. Write the findings the fixes answer to an ids file, each line as its round raised it, with no disposition, reason
   or conclusion of yours. The focus file holds the change's purpose only.
2. `"$S/review-brief.sh" --confirm <ids-file> --next-id "$("$S/pr-record.sh" "$R" <pr> next-id)" "$repo"
   <last-reviewed-sha>..<head> <focus-file> > <brief-file>`; spawn one fresh `fable` agent with the brief file's
   contents as its whole prompt.
3. Save its output verbatim and record it with `"$S/pr-record.sh" "$R" <pr> round <head> <findings>
   --brief <brief-file> --reviewer <agent id>`. Every id fixed and nothing new ends the review. A finding still open
   or a new one goes to the owner with the choice: fix and confirm once more, or merge with it recorded.
4. Master merged in after the review, conflicting nowhere, needs only a new gate at the tip (quick when master's new
   commits change nothing the heavy part reads); `pr-record.sh ready` accepts the reviewed commit under such merges.

---
name: green-light
description: Ask an approver for a branch's green light once gate and review agree, and merge only on their yes.
disable-model-invocation: true
argument-hint: <pr>
---
Arguments: $ARGUMENTS. `S=$(git rev-parse --show-toplevel)/standards/scripts`, in the repository or the worktree the
session works in. `R=$(gh api repos/{owner}/{repo} --jq .full_name)`. The rules are in
`.claude/rules/gates.md` and `.claude/rules/core.md`.

1. `"$S/pr-record.sh" "$R" <pr> render`, then `"$S/pr-record.sh" "$R" <pr> ready`. If it refuses, report why (a newer
   commit than the last gate or review, a failed gate, an open finding) and stop.
2. `gh pr ready <pr> -R "$R"` (where GitHub's GraphQL is unavailable, skip it: the ask is still made with what
   `pr-record.sh ready` printed), then put the ask `ready` printed to an approver in chat, with the deferred nits, any
   rejected findings and the version the merge would release (`"$S/next-version.sh" --at <full-sha>` with the flags the
   release workflow passes, once for each prefix it releases; exit 3 with nothing printed: none). Also name every
   security check of GitHub's that is missing or did not conclude `success` at that commit (`gh api
   "repos/$R/commits/<full-sha>/check-runs"`). One green light covers this branch at this commit only. A pull request
   that changes the approvers or a rule file (`CLAUDE.md`, `.claude/rules/`), a doc under `standards/docs/`, a script
   under `standards/scripts/` or a skill under `.claude/skills/` takes only the owner's yes, in chat
   (`.claude/rules/core.md`). Asked by email instead, it goes to an approver as `.claude/rules/core.md` says: the ask
   `ready` printed and a new one-time code, the code recorded on the pull request with the ask.
3. Only after an approver's explicit yes for that commit (`.claude/rules/core.md`), read the security checks of step 2
   again. `dependency-review` and code scanning (`CodeQL`, read once every `Analyze` run has ended) must both be there,
   and every check must have concluded `success`. One exception: a check that failed on findings it lists, when the
   approver accepted each of them by name. Wait for a check that still runs. A listed finding nobody accepted goes
   back to the approver. Any other check that is missing or did not end with `success`, a failure that lists no finding
   included, is started again, waited for and read again. Stop and report whatever still does not pass. Once every check
   has passed or is accepted, first
   `"$S/pr-record.sh" "$R" <pr> greenlight <full-sha> "<the approver's words, verbatim>" --by <approver> --via
   <chat|email message id>`, and after it `gh pr merge <pr> -R "$R" --merge --match-head-commit <full-sha>
   --delete-branch`, or, where `gh pr merge` cannot run, `"$S/pr-merge.sh" "$R" <pr> <full-sha>`. Then remove the local
   branch with its worktree, and close each issue it resolved with a comment naming the pull request.
4. Never rebase, squash or force-push. A refused or failed merge is reported, never retried by another route, except
   `pr-merge.sh` after `gh pr merge` failed only because GraphQL is unavailable.

# Local gates, branches and releases

Owner, 2026-11-09: "lets move all quality check away from github and towards local. On Github we only build releases.
… Once a new branch passes all quality gates and can go to prod, explicit green light
allows it to be merged into master." Then: "we need to make this a standard and all repos should comply it." And:
"lets do PRs just for the sake of transparency, but no action mintues spent on them".

## Pull requests for transparency, no remote quality checks

- **Every branch has a pull request, for transparency only.** It is opened when the branch is pushed, as a draft while
  the work goes on, and its body carries a `## Purpose` section, the change and the local gate's evidence. Marking it
  ready asks for an approver's green light. Only GitHub's security checks run on it (next), which cost nothing in a
  public repository.
- **GitHub runs no quality check, only its own security checks**: code scanning, secret scanning, and
  `dependency-review.yml`, which fails a pull request that brings in a package with a known vulnerability. A pull
  request merges only once they have passed too: whoever asks for the green light reads them first, at that commit, and
  names any that did not pass or still runs. Dependency review follows GitHub's list of known vulnerabilities, so it may
  fail with no change of ours: then the package is updated, or the approver names the finding and accepts it. No
  workflow runs tests, linters or type checks, and none builds on a pull request, a schedule or a push to any branch but
  master. A repository's workflows are this one, its release (on a push to master, or a version tag pushed by hand) and
  its deploy dispatches (`standards/docs/deploy.md`), nothing else.
- **No Dependabot version updates**: each would be a pull request nobody's gate ran on. GitHub opens one only for a
  package with a known vulnerability and a fixed version, and it goes through the gate and the approver like any other
  branch. Its commit is a `build`, which releases nothing: it ships with the next release. When that cannot wait, the
  raise is made on a branch of our own as a `fix(deps)` commit, and GitHub's pull request is closed. A dependency update
  is a branch like any other, and the local gate's vulnerability checks (`govulncheck`, `npm audit` and the like) are
  what notice one is due.

## When builds, tests and reviews run

Owner, 2026-11-17: "i want to be economical with builds, tests, reviews. we do it on important milestones, not for
every possible change localy".

- **While a branch is worked on**: the quick part (`make quick`, `./gate.sh --quick`) and the tests of the code being
  changed, when the change needs them. No full gate, end-to-end suite, browser drive or Fable review per commit or per
  fix.
- **The milestone is the green-light ask**: the branch is done and could go to production. Then, once: the full gate,
  the browser drive where a screen changed, the Fable review, one batch of fixes, and the steps below.
- **A branch that changes nothing the heavy part runs, builds or reads, and reaches no screen,** is gated with the
  quick part alone, at its milestone too: no full gate and no end-to-end suite (owner, 2026-11-18: "we need to
  prioritize development and moving fast instead of running full build and all tests plus e2e on any small changes").
  That is usually prose, `CLAUDE.md`, rule files and workflows. Its Fable review still runs.
- **Every pull request gets at least one Fable round, sized to the change** (owner, 2026-11-20), and every batch of
  fixes a confirm round; `pr-record.sh ready` refuses a head no round names. A line's pull request into a batch
  branch (next) is the exception.
- **Small related changes share one branch**, so they pass one milestone together.
- **A longer initiative, or parallel work in one repository, passes one milestone together** (owner, 2026-12-02).
  Its lines of work branch from a batch branch, `batch/<name>`, cut from master, each with a draft pull request into
  it. A line whose quick part passes is merged into the batch branch locally (`git merge --no-ff`, never a rebase)
  and pushed, which marks its draft pull request merged; that pull request is never marked ready, gets no Fable round
  and needs no green light. Generated files (the contract, types, the seed) are committed once, on the batch branch
  after the last line merges, so lines never conflict on them; a line may generate locally to run its own tests. Then,
  once, on the batch branch with current master merged in: the full gate, the end-to-end suites, the browser drive,
  the Fable review and its fixes. The batch branch's pull request is the one that asks for the green light.
- **Every merge that calls for a version is a release** (`## Releases`), so tickets meant to ship as one version
  pass one milestone on one branch or batch branch, never as separate merges into master.
- **A change that must ship alone** (a hotfix, a security fix) is made on a fresh branch from master, never from the
  batch branch, and passes its own milestone; the batch gets it when master is next merged into it.
- **A release, a TEST deploy and a production deploy** add no gate or review: they ship what passed at the merge.
- **A docs change** (Markdown only, no `CLAUDE.md`, rule file, `standards/docs/` file, skill or script, no new openspec
  change) needs the quick gate and a short Fable round; it is never bundled with code.

## The local gate

- **One command runs every gate**: `make check`, or the stack's equivalent (`npm run check`, `./gate.sh`), named in the
  repository's `CLAUDE.md`. It covers the stack's gates (`.claude/rules/<stack>.md`), the contract and spec checks, the
  previous release served on the candidate's schema, shell and workflow lint, the deploy's own tests, and the end-to-end
  suites. The lint is the same everywhere: `shellcheck -x -S warning` on every shell script,
  `actionlint -shellcheck="shellcheck -S warning"` on every workflow, and `openspec validate --all --strict` from the
  installed CLI where `openspec/` is kept.
- **It runs on the branch with current master merged in** (a merge, never a rebase), so what is green is what master
  will be.
- **Long gates run in the background**, output in `logs/*.log`, and their exit code is read. Never two gate runs in one
  tree.
- **One heavy gate at a time per machine.** Run side by side, gates starve each other and timing tests fail for reasons
  that are not the change's. The gate command runs the quick checks first, outside the lock (formatting, vet, lint,
  spec and contract checks), so a branch that fails one does not wait in the queue; then it runs the heavy part
  (tests, containers, builds, end-to-end suites) through `standards/scripts/gate-lock.sh`, whose lock is shared by
  every gate whose copy uses the same lock path (`$HOME/.local/state/gate/gate.lock`, overridable with
  `MACHINATOR_GATE_LOCK`). In a Makefile (a tab starts the recipe line):

  ```make
  check: quick
  	standards/scripts/gate-lock.sh $(MAKE) heavy
  ```

  Run the gate command itself, `mkdir -p logs && make check > logs/check.log 2>&1`; a call from inside a running gate
  runs directly. A gate command that does not take the lock yet is run wrapped: `standards/scripts/gate-lock.sh make
  check`.
- **The quick part runs on its own** (`make quick`, `./gate.sh --quick`), for a fixer before handing back. It includes
  `standards/scripts/check-columns.sh`, which fails a line the branch adds or changes that is over 120 characters, in
  files no formatter owns (a Markdown table row is exempt).
- **`standards/scripts/gate-run.sh <repo> <branch> --pr <n>`** runs a branch's gate in a fresh worktree, refuses one
  without current master merged in, exits with the gate's own code, keeps one log per run and records the result, with
  the log's hash, on the pull request.
- **A gate that could not run has failed.** Report it by name; "tests pass" and "this is tested" are different claims.
- **Every gate is deterministic**: tests, linters, type checks, schema checks. No AI-based check is a gate. The Fable
  review (below) is a required step before the green light, and only its validated findings count.

## The review before the green light

Owner, 2026-11-11: before anything merges into master, an independent Fable agent reviews it, the review is validated,
and fixes are made. Owner, 2026-11-12: "a fable review and then opus validates and orchestrates fixes, fable confirms
the fixes at the end".

1. **Gate first.** The branch passes its gate, with current master merged in, before the review starts;
   `pr-record.sh round` refuses a commit with no passing gate recorded.
2. **Review.** A fresh Fable agent, never the authoring session or a fork of it, reviews `git diff master...<branch>`
   at the gated commit. Its brief comes from `standards/scripts/review-brief.sh`: the diff, the
   change's purpose (the pull request's `## Purpose` or the openspec change) and the rules; never the author's
   conclusions, the gate evidence or earlier dispositions. One reviewer reviews one branch; that brief is its whole
   prompt, the change's purpose going in as the script's focus file. Its output is recorded verbatim with
   `pr-record.sh round … --brief <file> --reviewer <id>`; the orchestrator's own findings go in a round of their own
   (`--reviewer orchestrator`). Each finding is one line: id, severity, `file:line`, the defect, the failure and the
   fix. **blocking**: what ships would behave wrongly, lose or leak data, or break a rule. **should-fix**: a defect
   with a concrete failure that does not block the change. **nit**: wording, naming or style, with no failure.
3. **Validate.** The orchestrator (Opus) checks every finding against the code and marks it confirmed or
   rejected with its reason: the line that shows it, a test that fails, or why it does not hold. Every rejection is
   listed for the owner.
4. **Fix in one batch.** Every confirmed blocking and should-fix finding is fixed together, delegated by the model table
   (`.claude/rules/core.md`), a behaviour bug with a test that fails without the fix. The fixer runs the quick gate;
   then the new tip's gate is recorded before the confirm, the full gate if the fixes changed code and
   `gate-run.sh --quick --pr <n>` if not. Nits are listed for the owner and left unless the owner asks for them;
   they never hold up the green light. A fix only partly made is confirmed, and what is left is raised as a new
   finding of its own. A finding is deferred only to an issue or an openspec task, named in its reason (`#12`, an
   issue URL or `openspec/changes/<name>/tasks.md`); `pr-record.sh` refuses a deferral without one.
5. **Confirm**, after a batch of fixes. The orchestrator checks each fix against its finding and records it; then a
   fresh Fable agent reviews the fixes (`<last reviewed>..<new tip>`), given the findings they answer as raised (never
   their dispositions), and reports each as fixed or still open, and anything the fixes broke under a new id. With
   every one fixed and nothing new, the review ends. Anything it finds goes to the owner, who
   chooses: fix and confirm once more, or merge with it recorded.
6. **A plan gets one review.** A new openspec change before its code has steps 1 to 3 only; its open findings
   become tasks in the change. Other docs follow "When builds, tests and reviews run".
7. **Pilot first.** A change made the same way in more than two repositories is first made, reviewed and fixed in
   one of them; the rest copy the fixed version and then pass their own milestone.
8. **Recorded** with `standards/scripts/pr-record.sh`: each review's findings and each disposition
   as pull request comments, and a status block in the body (tip, last gate, last reviewed commit, open findings,
   green light). A gate record is the one `gate-run.sh --pr` posts; one typed by hand is not evidence.

The green light names the confirmed commit, or merges of master on top of it that conflict nowhere, after the gate
runs again at the tip. That gate is the quick part alone when the commits master brought change nothing the heavy part
runs, builds or reads (owner, 2026-12-02). `pr-record.sh ready` refuses the ask until tip and gate name that commit,
and the review names it or a commit it is only clean merges of master away from, with nothing open and the head not
behind its base or master; it flags a gate that failed and then passed at that commit. A review that could not run (no
Fable access, say) blocks the green light request; say so by name.

## Merging into master

- **A branch merges only on an approver's explicit green light, in chat or by an approving email
  (`.claude/rules/core.md`), for that branch.** Ask for it only when the branch passes every local gate, its review is
  confirmed, and it can go to production: mark its pull request ready, with the evidence on it (the status block and
  comments, the end-to-end counts, what the browser drive showed), and ask in chat, or by email with a one-time code,
  with the text `pr-record.sh ready` prints, and the version the merge would release, or that it releases none:
  `standards/scripts/next-version.sh --at <commit>` previews it, with the flags the release workflow passes, once for
  each prefix it releases.
- **GitHub's security checks are read again right before the merge**, at that commit: `dependency-review` and code
  scanning are there and every check concluded `success`, or failed only on findings it lists and the approver accepted
  by name. Only a listed finding can be accepted, never a check that is missing, still runs or ended any other way: wait
  for one that still runs, ask the approver about a listed finding nobody accepted yet, and start any other again.
  `pr-record.sh` and `pr-merge.sh` do not read them.
- **One green light covers one branch at one commit.** A new commit on the branch needs a new one; there is no standing
  permission to merge.
- **The approver's green light is recorded** on the pull request with `pr-record.sh greenlight <sha> "<the
  approver's words>" --by <approver> --via <chat|email message id>` before the merge; it is refused unless `ready`
  holds.
- **The merge** is the pull request's merge commit (`gh pr merge --merge --match-head-commit <sha> --delete-branch`),
  so the evidence stays on the pull request and no commit pushed after the green light slips in; where `gh pr merge`
  cannot run (GitHub's GraphQL unavailable), `standards/scripts/pr-merge.sh <repo> <pr> <sha>` makes the same merge
  commit. REST cannot take a pull request out of draft, so it merges one still in draft: `greenlit` holding (everything
  `ready` requires, and the recorded green light) stands in for the ready mark; then the local branch and worktree are
  removed. Never rebase, squash or force-push.
- The merge is the release: the release workflow tags and publishes the merge commit when its commits call for a
  version (`## Releases`).

## Releases

**A merge into master cuts the release** (owner, 2026-12-08: "Can we make versioning automated on merge to master?").
Until then a person or an agent pushed the tag after the merge (owner, 2026-11-09).

- The tag is `vX.Y.Z`; a Go library whose module lives in `golang/` keeps its `golang/vX.Y.Z` module tags. The version
  comes from the conventional commits since the last tag (`standards/scripts/next-version.sh`). A `Release-As: vX.Y.Z`
  footer (the tag itself, `golang/vX.Y.Z` for a Go module) on a commit of the merged branch sets a version the owner
  chose, even over a range that calls for none; one not above the latest tag is ignored with a warning, and one that
  is not a tag fails the run. With no version tag yet, the footer sets the first version. `--as X.Y.Z` does the same by
  hand. A `!` or `BREAKING CHANGE` footer on a ci, docs, chore, test, style or build commit bumps nothing.
- **The release workflow runs on every push to master.** `next-version.sh --at "$GITHUB_SHA" --push` tags the pushed
  commit with the workflow's own token, and the same run builds the artifact from that commit and publishes it: a tag
  pushed by `GITHUB_TOKEN` starts no workflow. Exit 3 with nothing printed (only ci, docs, chore, test, style or build
  commits) ends the run green with no release. Exit 3 naming a tag (a re-run, or a commit a later version already
  holds) builds that tag only if it has no release yet. Any other failure fails the run. Its runs share one
  `concurrency` group without cancel-in-progress, so two merges never compute one version; a merge whose queued run a
  later one replaced ships in that later version. Tagging needs only `contents: write`; the build keeps the
  permissions and read tokens its stack already names (`packages: write` for an image, `PACKAGES_READ_TOKEN`), and no
  personal token is added for the tag.
- **A version tag pushed by hand** (`next-version.sh --push`) starts the same build through `push: tags`: for a
  repository whose release workflow does not run on a merge yet, and for a merge whose run could not tag. Who may push
  one is the repository's own rule; where it names no one, only the owner.
- The build refuses a tag that is not on master or is already released. **It runs no tests**: the gates ran before the
  merge. A failed release is re-run, never re-tagged; a fix is a new version.

## TEST

- **TEST takes a release or a plain branch build** (owner, 2026-11-09). A branch build is built from a pushed commit,
  never a worktree or a dirty tree (whose version label comes out wrong), either locally from a clean clone or by the
  TEST deploy workflow on a dispatch that asks for one (owner, 2026-12-14; a cloud session holds no deploy key).
  Either way it names the commit whose gates passed, refuses to build any other, and is streamed on stdin to the TEST
  host's forced command, size-capped and
  checked against its checksums (`standards/docs/deploy.md`). A blank dispatch installs the newest release, never a
  branch. PROD installs published releases only.
- An agent deploys to TEST on its own, for a build whose gates passed, and checks the version it answers.

## End-to-end suites

- **They run only locally, in the gate, against a local backend**: the API tier whenever the backend, the contract,
  the seed or a migration changes, the browser tier whenever the UI changes. Never on GitHub and never against a
  deployed environment.
- **A suite targets only `localhost`, `127.0.0.1`, `[::1]` or a `*.localhost` name.** Its target resolution refuses
  every other host before it sends a request, and a unit test proves it.
- **Concurrent runs never share a port, a state directory or a container name**: two runs on one name stop each
  other's backend.
- A failing end-to-end test is fixed, never skipped or given a longer timeout.

## Fast gates

Owner, 2026-11-02: test time stays at a minimum without losing quality.

- A slow suite is profiled and fixed: one shared database container, its data on `tmpfs` or a template database,
  cheaper password hashing in tests, an injected clock instead of sleeps. It is never given a longer timeout or
  skipped.
- A test container is removed with its volumes (`docker rm -fv`); without `-v` every run leaves its data volume
  behind.

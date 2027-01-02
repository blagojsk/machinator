## Context

1.0.0 put a refusal in front of each act and left the code. What is removed is therefore unreachable already, apart from
the routes and commands that change the hub's own rows. The danger is not in what goes. It is in what monitoring quietly
reads from it.

## Decisions

**One release, built in two lines.** The agent's side and the hub's side share no file until `internal/model`. Inside
the hub every area meets in the same few files (the route table, the tool table, the page list, the parity test), so a
release per area would be a major version each with the same conflicts each time. Rejected: a pull request per area.

**The agent's gate stays ahead of its command switch.** An agent still answers every kind that is not a log kind with
`refused: this agent is monitor-only`, byte for byte, and never with "unknown command kind": hubs already released match
that text. The `CommandKind` constants stay as the list the gate's test walks, and as names an older hub still sends.

**What reads stored deploy rows for monitoring stays.** Three readers depend on rows that nothing writes any more:

- `containerProjects` decides which project a container belongs to. Without it, a restricted token or a member narrowed
  to one project would lose the logs of their own containers; with a wrong answer, they would read another's.
- `discoverOnHosts` leaves out machinator's own applications and managed databases, and `Stacks` names them as the
  owner. Without it, each old deploy would appear as a discovered application and its stack as nobody's.
- A check may be bound to an application, and health reads the binding.

They read `projects`, `environments`, `applications` and `databases` until those tables go. CLAUDE.md, tenancy: another
organization's resource stays a 404.

**Projects can be read and removed, not made.** With no deploy there is nothing to put in a new one. Removal stays, on
the API, MCP, the CLI and the dashboard's own page for access, since a row nobody can remove is worse than one nobody
can add. An application with live previews is removed like any other, since nothing can remove the previews first any
more; its container stays, and the CLI says so. Rejected: removing the hierarchy now, which would take away the
narrowing of people and tokens on a hub that relies on it.

**A limit that follows.** An application names its hosts by id. When such a host is removed and added again, its id is
new, so its old deploys are then listed as discovered, and only a person who reaches every project reads their logs. An
owner or an admin does. Rejected: a
door that changes an application's hosts alone, for a case that ends with these tables.

**A kept answer keeps every key.** The columns of a host that a removed feature wrote are still read and still in its
JSON. They go with the tables.

**Sealed rows are left alone, and the inventory stays whole.** `sealedColumns` keeps its ten entries: rotation, the
probe at start and `secrets status` are raw SQL over that list and need none of the removed types, and a shorter list
would strand rows under an old key. A hub starts with its key exactly as today. Rejected: keeping a list and a remove
command for each of nine kinds of credential, only so that a later command finds nothing. The change that retires the
key (#5, its fourth step) discards what belongs to removed features in one confirmed step. Until it ships, a provider's
token cannot leave this release's database by any command, so the upgrade notes ask for it to be removed on 1.0.0 first,
or revoked at the provider. Second factors are sealed under the same key and
are in use, so that change has to say what happens to them.

**Engines go whole.** They read, and do not act. But a target could be added only by an act, none can be added since
1.0.0, and nothing samples one. A page of series that ended is not monitoring. Retention keeps deleting their samples.
An agent that reads its targets from its own file remains a change of its own.

**Work an older release left under way is still failed at start.** A hub older than 1.0.0 may take this release
directly, so the pass stays, as plain updates in the store without the removed types. It also fails a runbook run that
waits for an approval and resolves that run's alert, since nobody can reject one any more.

**Retention keeps its statements for tables nobody writes**, so what an older release stored still ages out. Stored
backups are still not pruned.

**Old flags and variables are still accepted.** An agent unit written by any earlier `install.sh` may carry
`--deploy-root`, `--backup-root`, `--act-units`, `--monitor-only` or their variables, and a hub's environment
`MACHINATOR_HUB_INSTALLER_URL` and the like. Each parses, changes nothing and is named once in the log. An upgrade that
leaves a program unable to start takes the monitoring away.

**The update marker is still confirmed.** An agent older than 1.0.0 that its own hub updates straight to this release
starts with `update.pending` beside it. `internal/update` stays for that and for `hub update`.

**Removed doors answer as if they had never been there.** 404, an unknown tool, an unknown command. Rejected: keeping
each route to answer a sentence, which is what 1.0.0 was for. `refused: machinator only monitors` remains in the broker
alone, as the backstop for a kind that is not a log kind.

**`go.mod` does not change.** SSH mode keeps `golang.org/x/crypto`.

## Risks

- **Access widens, or is lost.** Tests written first, on rows seeded with SQL: a restricted token and a narrowed member
  read and follow the logs of their own project's container and not another's.
- **Old deploys come back as discovered applications.** A test with seeded rows, written first.
- **An older agent or hub stops working with this one.** A decode test of 1.0.0's report and of a command with every old
  field, and both pairs run by hand against the released 1.0.0 binary, then the hub put back to 1.0.0 on the same
  database.
- **A monitoring feature goes with its neighbour.** The list of kept routes, tools, commands and pages is pinned by
  tests, so one that disappears fails them.
- **Tests that covered what stays are deleted with what goes.** Coverage of the kept files is compared before and after.

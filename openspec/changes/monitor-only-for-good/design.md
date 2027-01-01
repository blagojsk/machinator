## Context

Two sides can hold the lock. The agent's is what makes a host safe, since a hub can be taken over; the hub's is what
keeps a person from pressing a button that can only fail.

## Decisions

**The agent's gate is unconditional, and its sentence stays.** `refuseMonitorOnly` loses its two settings. Its error
text stays `refused: this agent is monitor-only`, byte for byte, because hubs already released match it to stop
resending an engine configuration.

**The old settings are ignored, not refused.** Rejected: a usage error. An upgrade that leaves an agent unable to start
takes the monitoring away, which is worse than a line in the log. `--docker-read-only` keeps its meaning and loses its
condition, since every agent is monitor-only now.

**The hub refuses at the door and again at the queue.** A gate in the broker alone is too late: `Deploy` writes its rows
first, a tunnel or a server is created at the provider before any agent is asked, and a schedule would log a failure at
every tick. So each acting `Service` method refuses in its first statement, and `newCommand`, `newSelfUpdateCommand`,
`runCommand` and `queueOnly` refuse as the backstop for a path nobody listed. Both use `CommandKind.ReadOnly`, so there
is one list of the kinds.

**The loops are not started.** Rejected: letting them run into the refusal, which would write an event or an error at
every tick. The start-up pass that fails runs left `running` stays, since it only corrects rows, and so does the
release of ended snoozes.

**What only changes the hub's own rows stays.** Removing a schedule, an engine, a project or a credential is how a
person cleans up. Removing an engine sends nothing to the host. What would leave something behind at a provider or on a
host (a tunnel, a domain, a server, a database) is refused, so the row that names it is not lost.

**The refusal is a 403 and comes after authentication and scope.** CLAUDE.md: an action refused on a resource the caller
can see is a 403. The deploy webhooks have no caller to authenticate, so they answer it before any lookup, which tells a
stranger nothing about what exists.

**The relay tunnel is not reopened.** It is the one act an agent does unasked. Left in, it would hold open a way into
the host that no hub could close any more.

**An update in progress still confirms itself.** An older agent told to update by an older hub starts as this release
with `update.pending` beside it. Without the confirmation that marker stays for good; so it, and the way back to
`machinator.prev`, stay.

**No test-only switch.** Tests of the acting code behind the door go with the behaviour. A switch that turns acting on
again, in a test or not, is what this change exists to remove.

## Risks

- An entry point is missed. Three tests stand against it: every command kind through both agent paths, every acting tool
  and route against an empty queue and a provider that counts calls, and a scan that pins `model.Command{` to the
  broker.
- The code behind the door stays until it is removed and is no longer exercised. It cannot be reached, and its removal
  is the next change.

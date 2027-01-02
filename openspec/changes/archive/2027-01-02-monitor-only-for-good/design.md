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
every tick. So each acting `Service` method refuses, and `newCommand`, `newSelfUpdateCommand`, `runCommand` and
`queueOnly` refuse as the backstop for a path nobody listed. Both use `CommandKind.ReadOnly`, so there is one list of
the kinds.

**Who is asking comes first, then the refusal.** Role and reach are checked inside `Service`, some of them after a
lookup that answers 404. The refusal follows the last of those checks and precedes everything else. Rejected: refusing
in the first statement, which would tell a caller without the role something about the product and not about themselves,
and would answer 403 where CLAUDE.md asks for 404.

**The loops are removed, not left running into the refusal**, which would write an event or an error at every tick.
Their code goes in this change, because a loop nobody calls fails staticcheck. What they also did to rows alone, failing
what a stopped hub left under way, becomes one pass at start.

**Removing a record touches nothing else.** The side effects of removing a project, an environment or an application
(`reconfigureAffectedHosts`) go: they write DNS at a provider, past the broker. Rejected: refusing the removal while
domains or databases hang under it, since those can no longer be removed first and nobody could ever clean up. An act
whose whole point is what happens outside (a domain, a tunnel, a server, a database destroyed) is refused.

**Engines are not exempt.** `configure_engines` changes nothing on a host, and the sample is monitoring. It stays
refused because it is so for every monitor-only agent today, and because it carries the address of a database with its
password, which is the last thing that would keep the hub holding a key. An agent that reads its targets from its own
file is a change of its own if it is wanted.

**The CLI refuses by itself where it acts by itself.** `cloud server add` and `remove` call the provider, and the
deploy, task and runbook commands write rows, with no hub in between.

**The refusal is a 403 and comes after authentication and scope.** CLAUDE.md: an action refused on a resource the caller
can see is a 403. The deploy webhooks have no caller to authenticate, so they answer it before any lookup, which tells a
stranger nothing about what exists.

**The relay tunnel is not reopened.** It is the one act an agent does unasked. Left in, it would hold open a way into
the host that no hub could close any more.

**An update in progress still confirms itself.** An older agent told to update by an older hub starts as this release
with `update.pending` beside it. Without the confirmation that marker stays for good; so it, and the way back to
`machinator.prev`, stay.

**No test-only switch.** Tests of the acting code behind the door go with the behaviour, and so does what the `testing`
spec asks of them. A switch that turns acting on
again, in a test or not, is what this change exists to remove.

## Risks

- An entry point is missed. Four tests stand against it: every command kind through both agent paths; every act route
  and tool in the API's own table, each named as refused or kept, so a new one fails until somebody decides; provider
  fakes that count calls, under the hub and under the CLI; and a scan that pins a filled `model.Command` literal to the
  broker.
- The code behind the door stays until it is removed and is no longer exercised. It cannot be reached, and its removal
  is the next change.

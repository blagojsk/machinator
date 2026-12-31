## Context

An alert is a row that opens on one event kind and resolves on its pair. Seven kinds follow stored state, six follow a
state the hub keeps in memory or in `alert_rule_state`, two say that something restarted, and two wait on a person.

## Decisions

**Refuse while the problem stands, by one question for every kind.** `alertCause` asks the hub's last word on the
subject: the stored snapshot, the host's latest sample, the check's latest result, or the parts of the host's last
report that are not stored. A kind it does not know is refused, and a test walks every kind that opens an alert, so a
new one gets its answer when it is added. Closing needs `act` and writes an `action` event (`CLAUDE.md`, "Never, at
all"), and the three doors call the one `Service` method (`CLAUDE.md`, "The hub").

**No word is not gone.** A restarting Docker daemon empties the snapshot, an agent that has just started has looked up
no certificate and counted no update, and a hub that has just started remembers no report, so each refuses for as long
as a later report can still answer. An hour without Docker, certificates or a security count counts as gone, or an
alert on a host that dropped them could never be closed. A restart stands for its quiet window, since the next one
would raise the alert again. Rejected: closing anything and raising it again at the next report, which sends an
all-clear and a new alert for a problem that never went away.

**A close is checked again after it is written.** A report may bring the cause back between the question and the
update, and its event would find the alert still open. So the service asks, closes, asks again, and reopens the row if
the cause is there and no newer alert took its key. State is written before its event, so one of the two always sees it.
Rejected: asking inside the closing transaction, which holds one connection while it waits for another.

**The alert's row is the truth, not a memory of it.** Each report reads the host's open alerts once, and `timers.go`,
`osupdates.go` and `certs.go` decide from them; their own memory of what is open is gone, and with it the seeding after
a restart. A failed read skips the three for that report. Rejected: clearing the memory from the close, which a report
in flight would overwrite with its older copy. A rule's fired state is a row, so the closing transaction deletes it and
a reopen brings it back.

**An on-purpose removal is judged by the restart policy.** `no` says nothing was meant to bring the container back. The
policy comes from the inspect the agent already makes. Docker answers an empty name for the same meaning, so the agent
sends `no` for it and an empty value keeps one meaning: unknown. Rejected: `AutoRemove`, which misses a one-off that is
removed by hand. A compose project machinator runs itself is never a one-off: its services may well have no restart
policy, and the hub already knows when it removed one on purpose (`databases`, `preview-deployments`).

**Stopping is a closed channel.** `Service.Stop` ends every live stream, then closes the channel;
`http.Server.RegisterOnShutdown` calls it, and a parked poll, a feed and an MCP client's standing request select on
it. A poll that arrives later is answered at once with what is queued. A tail or a terminal can stay open for ever, so
its feed gets the reason and ends too, rather than holding every upgrade for ten seconds. Rejected: cancelling every
request's context, which would cut a deploy's result or an export short.

**A closed alert notifies like a resolved one.** Everyone who heard it open hears it close, with who closed it, and a
held one stays silent. It goes through `hub.AlertCloser`, found on the event handler as `AlertReleaser` is, so no false
recovery event is written.

## Risks

- A long-running container started without a restart policy no longer alerts when it is removed while running. It still
  alerts when it stops and stays. The event log keeps the removal.
- An application machinator did not deploy, in a compose file without restart policies, loses its alert for a container
  that is removed while running. The event log keeps the removal.
- For a minute after a hub restart most alerts on an online host cannot be closed; the next report ends that.

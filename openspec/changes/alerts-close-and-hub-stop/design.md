## Context

An alert is a row that opens on one event kind and resolves on its pair. Seven kinds follow stored state, six follow a
state the hub keeps in memory or in `alert_rule_state`, two say that something restarted, and two wait on a person.

## Decisions

**Refuse while the problem stands, by one question for every kind.** `alertCauseStands` asks the hub's last word on the
subject: the stored snapshot, the host's latest sample, the check's latest result, or the parts of the host's last
report that are not stored. Where the hub has no word (the container is gone, the host reports no certificates any
more, the hub has just restarted), the alert can be closed. Rejected: closing anything and raising it again at the next
report, which sends an all-clear and a new alert for a problem that never went away.

**A close is checked again after it is written.** A report may bring the cause back between the question and the
update, and its event would find the alert still open. So the service asks, closes, asks again, and reopens the row if
the cause is there and no newer alert took its key. State is written before its event, so one of the two always sees it.
Rejected: asking inside the closing transaction, which holds one connection while it waits for another.

**The alert's row is the truth, not the memory of it.** While `timers.go`, `osupdates.go` and `certs.go` remember an
alert as open they read its row before they decide. Rejected: clearing their memory from the close, which a report in
flight would overwrite with its older copy. A rule's fired state is a row, so the closing transaction deletes it.

**An on-purpose removal is judged by the restart policy.** `no` says nothing was meant to bring the container back. The
policy comes from the inspect the agent already makes. Docker answers an empty name for the same meaning, so the agent
sends `no` for it and an empty value keeps one meaning: unknown. Rejected: `AutoRemove`, which misses a one-off that is
removed by hand.

**Stopping is a closed channel.** `Service.Stop` closes it once, `http.Server.RegisterOnShutdown` calls it, and a
parked poll and an idle feed select on it. A poll that arrives later is answered at once with what is queued. A feed
that follows a tail or a terminal keeps the ten-second grace, so its last lines arrive. Rejected: cancelling every
request's context, which would cut a deploy's result or an export short.

**A closed alert notifies like a resolved one.** Everyone who heard it open hears it close, with who closed it, and a
held one stays silent. It goes through `hub.AlertCloser`, found on the event handler as `AlertReleaser` is, so no false
recovery event is written.

## Risks

- A long-running container started without a restart policy no longer alerts when it is removed while running. It still
  alerts when it stops and stays. The event log keeps the removal.
- Right after a hub restart an alert that lives in memory only can be closed although its cause stands; the host's next
  report opens it again.

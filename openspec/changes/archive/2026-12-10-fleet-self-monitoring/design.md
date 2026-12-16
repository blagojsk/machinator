## Context

The scope was agreed in chat on 2026-12-10, through the standards session. This file records the calls behind each
part and the alternative each one rejects. None of them adds a migration: `CLAUDE.md` asks for the owner's explicit
word for one, and none is needed.

## Decisions

### The allowlist filters on the agent

`--units` takes comma-separated `path.Match` globs (`app-*.service,nginx.service`), matched against the unit's
name. When it is set, only matching service units are reported, and `unit_logs` / `stream_unit_logs` refuse any other
unit with `unit not in this agent's allowlist`. When it is empty, every unit is reported, as today.

Rejected: a unit filter on routes. A route matches kind, host and severity (`hub` spec), and a fourth key would
change the route contract for every organization; a failing OS unit would still sit in the dashboard and the
`failed` units list. A host's owner knows which units are theirs; the hub does not.

### Restarts: the agent counts, the hub holds the alert open

The agent keeps, in memory, the last `NRestarts` per unit and the last `RestartCount` per container that a report
the hub **accepted** carried. Each report carries the rise since then as `restarts_since`. The baseline moves only in
the report loop's success callback, so a report that fails to post loses nothing: the next one carries the rise.

- The first sight of a unit or container is its baseline, `restarts_since` 0. An agent that restarts starts from a
  new baseline, so restarts while it was down are not reported.
- A count lower than the baseline is a new baseline, `restarts_since` 0. A redeploy replaces a container (same name,
  count 0), and a unit's count resets when it is stopped and started.
- `NRestarts` counts only restarts systemd made under `Restart=`, not `systemctl restart`, so a deploy or an
  operator's restart raises nothing. That is systemd's documented meaning and is checked on a real systemd (task
  5.2), not assumed. Docker's `RestartCount` is the same: the restart policy's restarts, not `docker restart`.

The hub raises `unit_restarted` (subject the unit) or `container_restarted` (subject the container's name), warning,
each time a report carries `restarts_since > 0`. They open an alert like any "down" kind. The repeats while it is open
are silent, which is the existing rule. The alert resolves through `unit_steady` / `container_steady` (info), which
ingest raises when that unit or container has had no rise for the quiet window, `MACHINATOR_HUB_RESTART_QUIET`
(default `1h`).

The "last rise" per (organization, host, kind, subject) is in the hub's memory. A hub restart (every deploy) would
lose it and strand the alert open, muting that unit for good. So the first report a host sends after the hub starts
seeds the map from that organization's open `unit_restarted` and `container_restarted` alerts for the host
(`OrgStore.OpenAlerts`), each treated as having risen at that moment. The alert then resolves one quiet window after
the hub came back, unless the unit keeps crashing.

Rejected:
- Cumulative counts stored by the hub. That needs a column on `units` and a migration.
- One-shot notifications for every rise. A crash loop would mail on every report, every 10 seconds.
- Leaving the alert open until an operator acts. Nothing would ever clear it.

### Timers are unit rows whose state the agent computes

`--timers` takes `name.timer=maxage` pairs (`shop-backup.timer=26h,db-restore-drill.timer=32d`). `maxage`
is a Go duration or a whole number of days with `d`, and a bare name means `26h`. The list declares what must run. A
timer that is switched off on purpose (today two apps' backups, and every restore drill) is left out
of the list until it is switched on.

The agent runs one `systemctl show --timestamp=unix -p Id,Description,LoadState,ActiveState,LastTriggerUSec,
ActiveEnterTimestamp,Unit <timers…>` per report, then one `systemctl show --timestamp=unix -p Id,ActiveState,
InactiveExitTimestamp <their services…>`. Each timer becomes one `model.Unit` row named after the timer:

| Condition, checked in this order | `active_state` | `sub_state` |
|---|---|---|
| `LoadState` is not `loaded` | `failed` | `not-found` |
| the timer's `ActiveState` is not `active` | `failed` | `disabled` |
| its service is `activating` and left `inactive` more than `maxage` ago | `failed` | `overrun` |
| its last trigger is more than `maxage` ago, or, if it never triggered, it became active more than `maxage` ago | `failed` | `missed` |
| otherwise | `active` | `waiting` |

Its service is also reported as a unit, whatever `--units` says, so a run that fails into `failed` raises
`unit_failed` for the service. The timer row does not repeat that failure: one failure, one mail.

These rows go through the existing units snapshot (`units` table: name, description, load and active and sub
state) and ingest's existing failed/recovered diff. So `unit_failed` names the timer with its sub-state, e.g.
`shop-backup.timer failed (missed)`, and a later good run raises `unit_recovered`. A `.timer` row's sub-state is
the agent's own word, not systemd's. The spec says so.

`--timestamp=unix` needs systemd 248 or later. Ubuntu 22.04 has 249 and 24.04 has 255. An older systemd fails the
`show` call. On a failed call, old systemd or a transient error, `Units` does not fail once a lookup has worked: it
reports the plain service units, and the timer rows it last computed, never as missed. Right after a restart the agent
does not yet know a timer's `Unit=` service, so until a lookup has worked its first 3 failures are an error, which
leaves the hub's snapshot alone; from the 4th, a lookup that never works must not blank the snapshot forever. The
report names every listed timer and its service in `units_unknown`, and the hub carries the previous rows it names,
and no others, forward instead of reading their absence as a recovery, so a lookup that never works costs only the
timers, never the plain services' alerts; one that lasts a restart quiet window raises `timers_unknown` (warning),
which `timers_known` resolves. `units_failed` stays for a failed unit list. A failed `NRestarts` read likewise sets
`restarts_unknown`, so the hub's steady sweep does not settle a unit it cannot see.

Rejected:
- Working the interval out from `NextElapseUSecRealtime - LastTriggerUSec`. The gap doubles exactly when a run was
  missed, which hides the miss.
- Parsing `OnCalendar` ourselves, or through `systemd-analyze calendar`. It is a second calendar implementation for
  a number the owner can write down.
- A separate `timers` table or event kind. That needs a migration, and failed/recovered already means the right
  thing.
- A `job-failed` timer sub-state. It mails a second time for a failure its service already reports.

### Monitor-only refuses on both command paths

`--monitor-only` makes the agent answer every command kind except `unit_logs`, `container_logs`, `stream_unit_logs`
and `stream_container_logs` with one result whose error is `refused: this agent is monitor-only`. The gate sits where
both paths start: `Execute` for queued commands, and `startStream` for streams, which runs beside the queue. A gate
in one of them alone would leave `open_terminal`, a root shell, reachable through the other. `self_update` is
refused like any other kind.

A test walks every `model.CommandKind` constant, so a kind added later is refused unless it is put on the read list
on purpose.

Rejected: a hub-side flag per host. A compromised or misconfigured hub is exactly what the switch must hold against,
so it lives on the host.

### `install.sh agent` takes its paths, its lists and its token

- `--bin-dir DIR` (default `/usr/local/bin`) and `--config-dir DIR` (default `/etc/machinator`). The unit is written
  with those paths: `ExecStart`, `EnvironmentFile`, and `ReadWritePaths`, which leaves out `DIR` when
  `--monitor-only` is given, since nothing then writes the binary. A host that also runs a hub can use
  `/opt/machinator-agent` and
  `/etc/machinator-agent`. The `mach` link is made in `--bin-dir`.
- `--units`, `--timers` and `--monitor-only` write `MACHINATOR_AGENT_UNITS`, `MACHINATOR_AGENT_TIMERS` and
  `MACHINATOR_AGENT_MONITOR_ONLY=true` into `agent.env`. A value containing whitespace, a quote, a backslash or `$`
  is refused, since systemd reads that file literally.
- `--token -` reads one line from standard input, so `host add` on the hub can be piped to the install on the target
  host with the token never on a command line. `--token VALUE` keeps working for existing callers.

Rejected: new default paths. Every host installed today would move its binary on the next re-run.

### Email with credentials requires STARTTLS and AUTH

For `smtp://` with a user, the sender fails the delivery with `alert: smtp server at <addr> offers no STARTTLS` or
`… no AUTH` before `MAIL FROM`. Without a user, the current behaviour stays: STARTTLS when offered, for a private
relay the operator trusts. `smtps://` is unchanged.

Rejected: `?tls=none` to opt out. Sending credentials, or alerts meant to be authenticated, in clear is never what
an operator with a password wants.

## Risks

- `NRestarts` semantics and the timer `show` output are checked on a real systemd, an OrbStack machine made for
  this branch (task 5.2), not only through fakes.
- `install.sh` has no test in the gate. `deploy/install_test.sh` (OrbStack) gains the new flags' cases and is run by
  hand for this branch.

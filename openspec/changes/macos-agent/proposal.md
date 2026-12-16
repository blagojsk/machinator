## Status

Backlog since 2026-09-20, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on no one; a Mac to run the agent on is needed before its collectors count as verified.

## Why

**What.** A macOS host as a supported agent target: darwin collectors that fill the same `model.Report` the
procfs ones do, launchd as the unit system behind the same `unit` vocabulary, a LaunchDaemon the installer
writes, and a self-update that fetches a darwin binary rather than a Linux one.

**Why this shape.** The seam is already there. The `agent` spec has every collector reading through a root it
is given — `/proc` and `/etc` as `fs.FS`, a `collect.Runner` for `systemctl` and `journalctl`, a dial function
for the Docker socket — because SSH mode needed one machine's files parsed by another machine's code. darwin
needs exactly that seam again: nothing under `/proc` exists, so the numbers come from `sysctl`, `vm_stat`,
`df`, `netstat -ib` and `top` through the `Runner` that `systemctl` already goes through, and a test feeds
those commands' output from `testdata/` the way the procfs tests feed a `/proc` tree.

**Why it waits.** Nothing waits on a person. It waits on one thing that cannot be checked from here: no check
in this repository runs on macOS, so every parser ships fixture-tested and nothing ships confirmed against a
running Mac until somebody runs it on one. The fixtures in this change are transcribed from a real macOS 26.5
host, which is evidence about one version of one Mac and not a verification of the agent.

`restart_unit` and the lifecycle verbs another change is adding — `start_unit`, `stop_unit`, `enable_unit`,
`disable_unit` — are named here and defined there; this change states only how each maps onto `launchctl`, so
whichever ships second inherits a mapping rather than inventing one.

## What Changes

- Adds darwin collectors filling `model.Sample` and `model.HostInfo` from `sysctl`, `vm_stat`, `df`, `mount`,
  `netstat -ib`, `top`, `ps`, `lsof` and `sw_vers`, run through the existing `collect.Runner`.
- Adds `Report.UnitSystem` — `""`, `"systemd"` or `"launchd"` — beside `Report.Systemd`, which keeps its exact
  meaning. No key is renamed or removed.
- Adds launchd as a unit system: `launchctl list` and `launchctl print` map onto `model.Unit`, and
  `restart_unit` becomes `launchctl kickstart -k`.
- Adds `log show` and `log stream` as `unit_logs` and `stream_unit_logs` on darwin, the predicate built from a
  label `model.ValidName` has already accepted.
- Adds a `os=` query parameter to `GET /api/agent/release/{version}/{arch}`, default `linux`, because that
  handler names the operating system itself today and would hand a Mac a Linux binary.
- Adds a LaunchDaemon plist at `/Library/LaunchDaemons/net.simonovski.machinator.agent.plist` and the darwin
  half of `deploy/install.sh agent`, which today refuses every host that is not Linux. It runs as root, as the
  systemd unit does and for the same reason, with the same three writable paths.
- Adds `--user _machinator` as the documented opt-out for a Mac that is to report and not act, since launchd's
  system domain is root's and a non-root agent is refused it.
- Adds the rule that the agent's Docker socket is detected at install time on darwin, since Docker Desktop and
  OrbStack both put it under the user's home and `MACHINATOR_AGENT_DOCKER` already exists to point at it.
- Adds no command kind, no route, no tool, no table and no migration.
- Adds no macOS runner to CI, and says in the `testing` spec what that leaves unverified.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `agent`: gains the darwin collectors, the launchd unit system and the darwin self-update. The seam, the
  command vocabulary, the outbound-only rule and the least-privilege rule are unchanged.
- `configuration`: gains how the agent's Docker socket is found on a Mac. No variable is renamed and no
  default changes.
- `api`: `GET /api/agent/release/{version}/{arch}` gains an optional `os=` parameter, default `linux`.
- `testing`: "A Linux host is needed for real numbers" becomes what a Mac now produces and what it still does
  not.

## Prerequisites

none (Blagoj); a Mac to run the agent on before the collectors can be called verified.

## Impact

Builds on `agent`, `collect`'s existing runner and filesystem seam, and `release`'s darwin/arm64 artifact,
which is already cut. Touches the `agent`, `configuration`, `api` and `testing` specs. No migration, no new
`model.CommandKind`, no new route, no new tool, no new table. One contract addition each to `model.Report`
(`unit_system`) and to `GET /api/agent/release/{version}/{arch}` (`os=`). `deploy/install.sh` and a new
`deploy/net.simonovski.machinator.agent.plist` change; `deploy/machinator-agent.service` does not.

**Least privilege carries over, and one guarantee does not.** The plist mirrors what the `agent` spec already
requires of the systemd unit: root, and the Docker socket, `/usr/local/bin` and `/var/lib/machinator` as the
whole of what is written. What does not carry over is enforcement — launchd has no `ProtectSystem=strict` and
no `ReadWritePaths`, so on a Mac that set is a statement about what the agent writes rather than a sandbox
that stops it writing elsewhere. The spec says so where it says the rest.

**darwin/arm64 only.** No darwin/amd64 binary is cut. Apple stopped selling Intel Macs in 2023, the machines
that remain are out of their support window before this is a fleet target, and adding one is a single line in
the release matrix on the day somebody has such a Mac. Nothing in this change assumes the architecture.

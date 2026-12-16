## ADDED Requirements

### Requirement: A darwin host's numbers come from commands read through the same runner seam

On darwin there is no `/proc` and no `/etc/os-release`, so `collect.Host`'s procfs readers SHALL report absence
and a darwin collector SHALL fill the same `model.Sample` and `model.HostInfo` from the commands below, run
through the `collect.Runner` `systemctl` already goes through. Every argument SHALL be a constant of this
package: nothing a caller supplied reaches any of them, and none of them is passed to a shell.

| Field | Command | Read as |
|---|---|---|
| `Sample.CPUPercent` | `top -l 2 -n 0 -s 1` | the **second** `CPU usage: <u>% user, <s>% sys, <i>% idle` line, reported as `100 - idle` |
| `Sample.MemTotal`, `HostInfo.MemTotal` | `sysctl -n hw.memsize` | bytes |
| `Sample.MemUsed` | `vm_stat` and `sysctl -n hw.pagesize` | (`Pages active` + `Pages wired down` + `Pages occupied by compressor`) × page size; free, inactive, speculative and purgeable pages are left out, which is what "excluding reclaimable cache and buffers" means here |
| `Sample.SwapTotal`, `Sample.SwapUsed` | `sysctl -n vm.swapusage` | `total = 14336.00M  used = 13870.31M  free = 465.69M`, each a megabyte figure |
| `Sample.Load1/5/15` | `sysctl -n vm.loadavg` | `{ 6.19 6.85 5.63 }` |
| `Sample.NetRx`, `Sample.NetTx` | `netstat -ib` | `Ibytes` and `Obytes` summed over the `<Link#N>` rows alone, `lo0` excluded |
| `Sample.DiskTotal`, `Sample.DiskUsed`, `Sample.Mounts` | `df -k -l` and `mount` | 1024-byte blocks from `df`, the filesystem type from `mount`'s `(apfs, …)` parenthesis |
| `HostInfo.OS` | `sw_vers` | `ProductName` and `ProductVersion` joined by a space, e.g. `macOS 26.5.2` — `/etc/os-release`'s `PRETTY_NAME` has no darwin equivalent |
| `HostInfo.Kernel` | the `kern.osrelease` sysctl | already read by `collect.kernelRelease` on darwin |
| `HostInfo.BootTime` | `sysctl -n kern.boottime` | `{ sec = 1788354203, usec = 56493 }`, the seconds field |
| `Report.Processes` | `ps -axo pid,ppid,user,%cpu,rss,lstart,command` | the union of the top 20 by `%cpu` and the top 20 by `rss`, deduped, as on Linux |
| `Report.Listeners` | `lsof -nP -iTCP -sTCP:LISTEN -iUDP -FpcnPt` | one listener per socket, its owning pid and command from the same output |

`HostInfo.Hostname`, `HostInfo.Arch` and `HostInfo.CPUs` SHALL stay on `collect.LocalSystem`, which reads them
from the operating system on every platform and needs nothing darwin-specific.

Two fields SHALL be reported as absent rather than guessed. A process's `CPUPercent` from `ps` is that
process's average since it started, not a delta over the interval — it SHALL be reported as `ps` gives it, and
this requirement is where that difference is recorded rather than left for a reader to discover from a graph.
A mount under `/System/Volumes` SHALL be left out of `Sample.Mounts`: APFS volumes in one container each report
the container's whole capacity, so keeping them would count the same bytes four times over.

`nettop` SHALL NOT be used for network counters. It wants a terminal, runs until it is stopped, and reports a
rate rather than the since-boot counter `model.Sample` carries; `netstat -ib` answers once and exits.

#### Scenario: A darwin report carries host metrics with no procfs present
- **WHEN** the agent runs one report cycle on a macOS host
- **THEN** `Sample.CPUPercent`, `MemUsed`, `SwapUsed`, `Load1`, `NetRx`, `NetTx` and `Mounts` are filled from
  `top`, `vm_stat`, `sysctl`, `netstat -ib`, `df` and `mount`
- **AND** `HostInfo.OS` is `sw_vers`'s product name and version

#### Scenario: Only the link rows of netstat are summed
- **WHEN** `netstat -ib` reports one interface once per address it holds
- **THEN** only that interface's `<Link#N>` row is summed, so its bytes are counted once
- **AND** `lo0` is left out

#### Scenario: A synthetic APFS volume is not counted as its own filesystem
- **WHEN** `df -k -l` reports `/System/Volumes/VM` with the same container capacity as `/`
- **THEN** that mount is left out of `Sample.Mounts` rather than counted a second time

### Requirement: The darwin parsers are ordinary Go, selected at run time rather than compiled away

Every parser of the command output above SHALL live in a file with no build constraint, so it compiles and is
tested on Linux and on darwin alike; only the choice of which collector the agent builds SHALL be behind a
build tag or a `runtime.GOOS` check. A parser behind `//go:build darwin` would never be compiled by this
project's own test run, which is a Linux one, and an untested parser of a format nobody in CI can produce is
the failure this rule exists to prevent.

#### Scenario: The darwin parsers are exercised by a Linux test run
- **WHEN** `go test -race -count=1 ./internal/collect/...` runs on Linux
- **THEN** every darwin parser is compiled and exercised against its `testdata/` fixtures

### Requirement: launchd is the unit system on a darwin host, mapped onto the unit record

A darwin agent SHALL collect units from launchd: `launchctl list` for the whole set and `launchctl print
system/<label>` for one, mapped onto `model.Unit` as follows, and `Report.UnitSystem` SHALL be `launchd`.

| `model.Unit` field | From launchd |
|---|---|
| `Name` | the label, e.g. `com.apple.cloudphotod`, with no suffix added — a launchd label is already the whole name |
| `Description` | the `program` or first `arguments` entry from `launchctl print`, empty when it prints neither |
| `LoadState` | `loaded` for a label `launchctl list` names; `not-found` for a label it does not |
| `ActiveState` | `active` when the `PID` column is a number; `failed` when it is `-` and the `Status` column is not `0`; `inactive` when it is `-` and `Status` is `0` |
| `SubState` | `running` when the `PID` column is a number, `exited` otherwise |

`launchctl list`'s `Status` column SHALL be read as launchd states it: `0` is a clean last exit, a positive
number is that exit code, and a negative number is the signal the last run was terminated by — `-9` is a kill,
not an exit code of nine. A negative status SHALL map to `failed` exactly as a positive one does.

The vocabulary SHALL NOT grow a word for this. A launchd service is a **unit**, as a systemd service is, and
nothing in the hub, the API, the dashboard or a tool learns a second name for the same idea.

#### Scenario: A running launchd job is an active unit
- **WHEN** `launchctl list` reports a label with a numeric PID
- **THEN** the unit's `ActiveState` is `active` and its `SubState` is `running`

#### Scenario: A job killed by a signal is a failed unit
- **WHEN** `launchctl list` reports a label with no PID and a `Status` of `-9`
- **THEN** the unit's `ActiveState` is `failed`

### Requirement: `Report.UnitSystem` names which unit system filled `Report.Units`

`model.Report` SHALL carry `UnitSystem` (`unit_system`): `""` where no unit system was found, `"systemd"`, or
`"launchd"`. `Report.Systemd` SHALL keep exactly the meaning it has — systemd is present — and SHALL therefore
be `false` on every darwin host; it SHALL NOT be repurposed to mean "some unit system answered", because a key
in a contract agents parse is added, never redefined. The hub SHALL ingest `Report.Units` whenever
`UnitSystem` is non-empty rather than whenever `Systemd` is true, and SHALL record a host's unit system so a
reader knows which verbs apply to its units.

#### Scenario: A darwin report carries units with `Systemd` false
- **WHEN** a macOS host reports units collected from launchd
- **THEN** `Report.Systemd` is `false`, `Report.UnitSystem` is `launchd`, and `Report.Units` carries them
- **AND** the hub ingests those units

#### Scenario: A host with neither unit system names none
- **WHEN** a host has neither systemd nor launchd
- **THEN** `Report.UnitSystem` is `""` and `Report.Units` is empty, never null

### Requirement: The unit command kinds map onto launchctl on a darwin host

On a darwin host `restart_unit` SHALL run `launchctl kickstart -k system/<label>` — `-k` because kickstart
without it starts a job that is not running and does nothing to one that is, which is not a restart.

The lifecycle verbs being added by the change that defines them — `start_unit`, `stop_unit`, `enable_unit` and
`disable_unit` — SHALL map onto `launchctl kickstart system/<label>`, `launchctl kill SIGTERM system/<label>`,
`launchctl enable system/<label>` and `launchctl disable system/<label>`, with `launchctl bootstrap system
<plist>` and `launchctl bootout system/<label>` where a job has to be loaded or unloaded rather than only
marked. This requirement states the mapping; it does not define those kinds, and adding them is that change's
work.

The label SHALL pass `model.ValidName` before it is used, rejected and never sanitised, exactly as a unit name
is on Linux — a launchd label is dots and hyphens, which `model.ValidName` already accepts. No new
`model.CommandKind` is added by this change.

#### Scenario: A restart on a Mac kickstarts the job
- **WHEN** `restart_unit` runs on a darwin host for a label that passes `model.ValidName`
- **THEN** the agent runs `launchctl kickstart -k system/<label>`
- **AND** the result carries that command's combined stdout and stderr

#### Scenario: An invalid label is refused before launchctl is reached
- **WHEN** `restart_unit` names a target `model.ValidName` refuses
- **THEN** the agent answers a result whose `ok` is `false` and runs nothing

### Requirement: A darwin host's unit logs come from the unified log

`unit_logs` and `stream_unit_logs` SHALL reach darwin's unified log rather than `journalctl`: `log show
--predicate 'subsystem == "<label>" OR process == "<label>"' --style syslog --last <since>` and `log stream`
with the same predicate. The predicate SHALL be assembled from a label `model.ValidName` has already accepted
and from nothing else — it is a query language, not a shell, and a caller-supplied string belongs in neither.
`match` SHALL filter in Go, case-insensitively, exactly as it does on Linux, and SHALL NOT be passed to the
predicate.

A `since` SHALL become `--last <value>` for a duration or a day count and `--start <value>` for an RFC 3339
time. `log show` is slower than `journalctl` and SHALL stay inside the agent's own 25-second bound for an
ordinary kind, answering with what it has and saying so rather than running past it.

#### Scenario: A log read on a Mac never puts caller text in the predicate
- **WHEN** `unit_logs` runs on a darwin host with a `match` set
- **THEN** the predicate names only the validated label
- **AND** the `match` filtering happens in Go, case-insensitively

### Requirement: Self-update names the operating system it is asking for

`GET /api/agent/release/{version}/{arch}` SHALL take an optional `os` query parameter, `linux` when it is
absent, and SHALL serve the release asset for that operating system and architecture. The hub names the
operating system itself today, so a darwin agent asking for `arm64` would be handed a Linux binary, write it
over itself and fail to restart — the marker file would restore `machinator.prev`, but the agent would have
downloaded, verified and installed a binary that cannot run on it first.

A darwin agent SHALL send `os=darwin`. Everything else about `self_update` SHALL be unchanged: the SHA-256 in
`X-Machinator-Sha256`, `machinator.new` beside the running binary, the rename to `machinator.prev`, the
`update.pending` marker, the two minutes to report, and the restore on failure. On darwin the restart after
the agent exits SHALL come from the LaunchDaemon's `KeepAlive`, which is `Restart=always`'s counterpart.

#### Scenario: A darwin agent is served a darwin binary
- **WHEN** an agent on macOS runs `self_update` and requests `os=darwin`
- **THEN** the hub serves the darwin release asset for that version and architecture

#### Scenario: A request with no os parameter is still served a Linux binary
- **WHEN** `GET /api/agent/release/{version}/{arch}` is requested with no `os` parameter
- **THEN** the hub serves the linux asset, as it does today

### Requirement: The agent installs on darwin as a LaunchDaemon running as root

`deploy/install.sh agent` SHALL install on darwin as well as on Linux, refusing neither: it SHALL place the
binary at `/usr/local/bin/machinator` with its `mach` symlink and write
`/Library/LaunchDaemons/net.simonovski.machinator.agent.plist` with `RunAtLoad`, `KeepAlive`, the hub URL and
the host token in `EnvironmentVariables`, and the plist at mode 0600 owned by root — a plist holding a host
token is readable by whoever can read the file. It SHALL load it with `launchctl bootstrap system` and restart
it with `launchctl kickstart -k` when it is already loaded. `deploy/install.sh hub` SHALL stay Linux-only.

The plist SHALL run the agent **as root**, for the reason `deploy/machinator-agent.service` does: the agent
restarts units and reads the Docker socket, and launchd's system domain — where every LaunchDaemon on the
machine lives — is root's. An agent that cannot act on it could report a failed unit and do nothing about it,
which is the opposite of what this system is for.

The writable set SHALL be as narrow as the systemd unit's and SHALL be the same three things it names: the
Docker socket, `/usr/local/bin` (where a self-update writes and swaps in the new binary), and
`/var/lib/machinator` (the deploy root and the backup root, `StateDirectory=machinator`'s counterpart). There
is no systemd bus socket to add, because launchd is reached through `launchctl` rather than through a socket.
A Mac that deploys SHALL need `git` and `docker compose` installed, exactly as a Linux host does.

How narrow that set is enforced SHALL be stated rather than implied. launchd has no `ProtectSystem=strict` and
no `ReadWritePaths`: the systemd unit's writable set is enforced by the kernel, and the plist's is a statement
about what the agent writes, not a sandbox that stops it writing elsewhere. That is a weaker guarantee than
the Linux unit's, and this requirement is where it is said so rather than a footnote in a script.

`--user _machinator` SHALL be the documented opt-out for a read-only Mac: the installer SHALL then create a
dedicated `_machinator` user and group, give it ownership of `/usr/local/bin` and `/var/lib/machinator`, and
write the plist with `UserName` set to it. Its one consequence SHALL be stated where the option is offered:
the system domain is root's, so `launchctl kickstart`, `kill`, `enable`, `disable`, `bootstrap` and `bootout`
against a `system/<label>` are refused for a non-root caller, and such a Mac reports fully and acts on nothing
in the system domain. `restart_unit` and the lifecycle verbs SHALL then answer a result carrying launchd's own
refusal, exactly as a host with no `script` answers `open_terminal`.

#### Scenario: The installer sets up a Mac
- **WHEN** `deploy/install.sh agent --hub <url> --token <token>` is run as root on macOS
- **THEN** it installs the binary, writes the LaunchDaemon plist at mode 0600 running as root, and bootstraps
  it into the system domain

#### Scenario: A root agent restarts a system daemon
- **WHEN** `restart_unit` runs on a Mac installed with the default plist and names a `system/` label
- **THEN** `launchctl kickstart -k system/<label>` runs and the result carries its combined output

#### Scenario: A read-only Mac is refused the system domain
- **WHEN** `restart_unit` runs on a Mac installed with `--user _machinator` and names a `system/` label
- **THEN** the agent answers a result whose `ok` is `false`, carrying launchd's own refusal
- **AND** nothing on the host is changed

## MODIFIED Requirements

### Requirement: A collector reports absence rather than an error when its subsystem is missing

A collector whose subsystem is not present on the host SHALL report that absence on the `model.Report` rather
than failing the report.

#### Scenario: systemctl is not installed
- **WHEN** `systemctl` is missing on the host
- **THEN** `Report.Systemd` is `false`

#### Scenario: The Docker socket is missing or unreadable
- **WHEN** the Docker socket cannot be reached
- **THEN** `Report.Docker` is `false`
- **AND** `Report.ContainerSamples` is empty

#### Scenario: /proc is absent
- **WHEN** `/proc` is absent from the collector's root
- **THEN** process collection and listener collection each report an empty, non-nil slice rather than an error

#### Scenario: launchctl is not present
- **WHEN** `launchctl` is missing on a host
- **THEN** `Report.UnitSystem` is `""` and `Report.Units` is empty, never null

#### Scenario: lsof is not installed on a Mac
- **WHEN** `lsof` is missing, or refuses a socket owned by another user
- **THEN** listener collection reports an empty, non-nil slice, or that listener with a `PID` of 0, rather than
  failing the report

#### Scenario: One command of a darwin report fails
- **WHEN** one of `top`, `vm_stat`, `sysctl`, `df`, `mount`, `netstat` or `sw_vers` fails or is missing
- **THEN** the fields it would have filled are left at their zero values and the rest of the report still
  succeeds

### Requirement: One report cycle runs every interval and gathers host metrics

The agent SHALL run one report cycle every `interval` (default 10 s). Within a cycle, on a host whose metrics
come from procfs, `collect.Host` SHALL read `/proc/stat`, `/proc/meminfo`, `/proc/loadavg`, `/proc/net/dev`,
`/proc/uptime`, `/etc/os-release` and `/proc/mounts`, then `statfs` `"/"` and every real filesystem
`/proc/mounts` names, deduped by device. On a darwin host the same cycle and the same interval SHALL fill the
same fields from the commands named in "A darwin host's numbers come from commands read through the same
runner seam", deduped by device in the same way.

#### Scenario: A report includes every real filesystem exactly once
- **WHEN** `/proc/mounts` names the same device under more than one mount point
- **THEN** the report's filesystem usage entries are deduped by device

#### Scenario: A darwin cycle runs at the same interval
- **WHEN** the agent runs on macOS with the default interval
- **THEN** it produces one full report every 10 seconds, filled from the darwin commands

### Requirement: CPU percent is a delta since the previous sample

Host CPU percent SHALL be the delta of busy over total jiffies since the previous read of `/proc/stat`, and a
process's own CPU percent SHALL be the delta of that process's own utime+stime jiffies over the same interval
the delta of `/proc/stat`'s own total jiffies implies. The first sample of a run SHALL report 0 for both.

On a darwin host there is no cumulative CPU counter reachable through a command, so the delta SHALL be `top`'s
own: `top -l 2 -n 0 -s 1`'s second `CPU usage` line is a delta over the one second between its two samples,
and the host's CPU percent SHALL be `100 - idle` from that line. The first sample of a run on darwin is
therefore a real figure rather than 0, and a process's own CPU percent there is `ps`'s average since that
process started rather than a delta at all. Both differences are stated here so a reader comparing a Linux
host with a Mac knows which number each is.

#### Scenario: The agent's first report since starting
- **WHEN** the agent produces its first report since it started
- **THEN** the host's CPU percent is 0
- **AND** every process's CPU percent is 0

#### Scenario: The agent's first report on a Mac
- **WHEN** an agent on macOS produces its first report since it started
- **THEN** the host's CPU percent is `100 - idle` from `top`'s second sample, not 0
- **AND** every process's CPU percent is that process's average since it started

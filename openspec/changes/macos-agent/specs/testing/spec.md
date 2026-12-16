## MODIFIED Requirements

### Requirement: A Linux host is needed for real numbers

On macOS the `/proc` and systemd collectors SHALL report absence; the darwin collectors SHALL produce the host
metrics, the launchd units and the process and listener inventories, and the Docker collector SHALL produce
data when a socket the agent's user can reach is configured. What still needs a Linux host is a real `/proc`
tree and real systemd behaviour — a unit's `sub_state` through a restart, a `journalctl` follow, the systemd
unit's own hardening — and an OrbStack machine (`orb create ubuntu`) has systemd.

No macOS runner SHALL be added to CI. It is the one runner this project would pay for, and the whole of what
it would buy is the last step of a chain whose earlier steps are already covered: every darwin parser is
compiled and exercised on the Linux runner against `testdata/` fixtures, because no parser is behind a
`//go:build darwin` constraint — see the `agent` spec.

What that leaves unverified SHALL be stated rather than implied. Until somebody runs the agent on a Mac,
nothing confirms that `top`, `vm_stat`, `sysctl`, `df`, `mount`, `netstat -ib`, `sw_vers`, `ps`, `lsof` and
`launchctl` emit on that machine's macOS version the output the fixtures were transcribed from; that
`launchctl kickstart -k` restarts a job and reports what the fixtures assume; that a `log show` predicate
returns a job's lines; that the LaunchDaemon starts, keeps alive and survives a self-update; and that a Docker
socket under a user's home is reachable at all by the daemon's user. The fixtures in `internal/collect/
testdata` SHALL name the macOS version they were taken from, so a later mismatch is a version difference
somebody can see rather than a mystery.

#### Scenario: Driving a hub and an agent on macOS
- **WHEN** a hub and an agent are run against a scratch database on macOS
- **THEN** the `/proc` and systemd collectors report absence and the darwin, launchd and Docker collectors
  produce the data

#### Scenario: Real collector numbers are needed
- **WHEN** real `/proc` or systemd numbers are needed for a manual check
- **THEN** the check runs on a Linux host, such as an OrbStack machine created with `orb create ubuntu`

#### Scenario: The darwin collectors are tested without a Mac
- **WHEN** the test suite runs on the Linux runner
- **THEN** every darwin parser is exercised against its `testdata/` fixtures
- **AND** no macOS runner is required for the suite to pass

#### Scenario: A fixture names the macOS version it came from
- **WHEN** a darwin fixture is added to `internal/collect/testdata`
- **THEN** it records the macOS version whose command produced it

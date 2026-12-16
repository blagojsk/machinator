## ADDED Requirements

### Requirement: The agent's Docker socket is found at install time on a Mac

`MACHINATOR_AGENT_DOCKER`/`--docker` already names the socket the Docker collector dials, with the default
`/var/run/docker.sock` and empty disabling the collector, and this change SHALL add no second variable for the
same setting. What SHALL change is how a value is arrived at on darwin, where that default usually names
nothing: a Docker installation on a Mac runs inside a virtual machine and puts its socket under the user's own
home, `~/.docker/run/docker.sock` or `~/.orbstack/run/docker.sock` depending on which is installed, and only
optionally links `/var/run/docker.sock` to it.

`deploy/install.sh agent` on darwin SHALL therefore look for a socket — `/var/run/docker.sock`, then
`$HOME/.docker/run/docker.sock`, then `$HOME/.orbstack/run/docker.sock` for the user running the installer —
and SHALL write the first one it finds into the LaunchDaemon plist's `EnvironmentVariables` as
`MACHINATOR_AGENT_DOCKER`. `--docker <path>` given to the installer SHALL win over anything it found, and
`--docker none` SHALL write an empty value, which disables the collector as it already does.

Two things SHALL be said plainly rather than discovered. A socket under a user's home exists only while that
user is logged in and their virtual machine is running, so a Mac whose Docker is not running reports
`Report.Docker` `false`, which is absence and not an error, rather than the agent failing to start. And who
can reach it depends on how the agent was installed: the default LaunchDaemon runs as root and reaches a
socket under any user's home, while the `--user _machinator` opt-out described in the `agent` spec usually
will not, and reports the same absence.

#### Scenario: The installer finds a socket under the user's home
- **WHEN** `deploy/install.sh agent` runs on a Mac where only `~/.orbstack/run/docker.sock` exists
- **THEN** it writes that path as `MACHINATOR_AGENT_DOCKER` into the LaunchDaemon plist

#### Scenario: An explicit socket path wins over detection
- **WHEN** `deploy/install.sh agent --docker /var/run/docker.sock` is run on a Mac
- **THEN** that path is written, whatever the detection would have found

#### Scenario: The default root agent reaches a socket under a user's home
- **WHEN** the configured socket belongs to a logged-in user and the agent runs as root, as it does by default
- **THEN** the Docker collector reads it and `Report.Docker` is `true`

#### Scenario: A socket the agent's user cannot reach is absence
- **WHEN** the configured socket belongs to a logged-in user and the agent was installed with `--user
  _machinator`
- **THEN** `Report.Docker` is `false` and `Report.ContainerSamples` is empty
- **AND** the agent keeps reporting everything else

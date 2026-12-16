## ADDED Requirements

### Requirement: The agent reports the certificate each listed site serves

When `MACHINATOR_AGENT_CERTS` lists `name[@host:port]` entries, the agent SHALL complete a TLS handshake to each
entry's address (default `127.0.0.1:443`) with `name` as SNI, verify the leaf against the root pool, `name` and the
intermediates the server sent, and report each entry in `certificates` as `name`, `not_after` (the leaf's `NotAfter`,
RFC 3339, `null` when no leaf was received) and `error` (empty when verified). The lookups SHALL run beside the report
loop, never inside it: a report SHALL read the last results and SHALL NOT wait on a handshake. A verified entry SHALL
be looked up again an hour after its last lookup and a failed one after five minutes, each handshake bounded by 10s.
An entry SHALL report `error` only after two consecutive failed lookups; after one it repeats its last result.
`certificates` SHALL be `[]`, never `null`, when no entry is listed.

#### Scenario: A valid certificate
- **WHEN** the origin serves a trusted certificate for `shop.example.com` valid for 60 more days
- **THEN** the report carries that entry with its `not_after` and an empty `error`

#### Scenario: A certificate for another name
- **WHEN** the origin answers SNI `blog.example.com` twice in a row with a certificate that does not cover that name
- **THEN** the entry's `error` says the name does not match, and its `not_after` is the served leaf's

#### Scenario: A proxy restart
- **WHEN** one lookup is refused and the next, five minutes later, verifies
- **THEN** no report carries an `error` for that entry

#### Scenario: A dead origin does not delay the report
- **WHEN** every listed origin times out
- **THEN** reports go out on their interval, carrying the last results

## MODIFIED Requirements

### Requirement: install.sh agent takes its paths, its lists, the monitor-only switch and a token on standard input

`deploy/install.sh agent` SHALL accept `--bin-dir DIR` (default `/usr/local/bin`), `--config-dir DIR` (default
`/etc/machinator`), `--units LIST`, `--timers LIST`, `--certs LIST` and
`--monitor-only`, and SHALL write the unit with
`ExecStart=<bin-dir>/machinator agent`, `EnvironmentFile=<config-dir>/agent.env`, and a `ReadWritePaths` that leaves
out the bin directory when `--monitor-only` is given. It SHALL write `MACHINATOR_AGENT_UNITS`,
`MACHINATOR_AGENT_TIMERS`, `MACHINATOR_AGENT_CERTS` and `MACHINATOR_AGENT_MONITOR_ONLY=true` into `agent.env`,
refusing a value that holds whitespace, a quote, a backslash or `$`. `--token -` SHALL read the token from the first
line of standard input.

#### Scenario: A monitor-only install beside a hub
- **WHEN** `install.sh agent --hub URL --token - --bin-dir /opt/machinator-agent --config-dir /etc/machinator-agent
  --monitor-only` runs with the token on standard input
- **THEN** `/usr/local/bin/machinator` and `/etc/machinator` are left untouched
- **AND** a `--certs` list is written to `agent.env` as `MACHINATOR_AGENT_CERTS`, so re-running the installer keeps
  the watched certificates
- **AND** the token appears in `/etc/machinator-agent/agent.env` and on no command line

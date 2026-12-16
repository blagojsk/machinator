## ADDED Requirements

### Requirement: Fleet-monitoring variables for the agent and the hub

The agent and the hub SHALL read these variables, each with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_AGENT_UNITS` | `--units` | empty | comma-separated `path.Match` globs; when set, only matching service units are reported |
| `MACHINATOR_AGENT_TIMERS` | `--timers` | empty | comma-separated `name.timer=maxage` pairs; each listed timer is reported as a unit row |
| `MACHINATOR_AGENT_MONITOR_ONLY` | `--monitor-only` | `false` | the agent refuses every command kind but the four log kinds |
| `MACHINATOR_HUB_RESTART_QUIET` | `--restart-quiet` | `1h` | how long a unit or container must go without a restart before its restart alert resolves |

An invalid glob, an invalid `maxage`, or a timer name that does not end in `.timer` SHALL refuse to start the agent,
naming the value.

#### Scenario: A bad timer entry
- **WHEN** the agent starts with `MACHINATOR_AGENT_TIMERS=shop-backup=26h`
- **THEN** it exits with a usage error naming `shop-backup`

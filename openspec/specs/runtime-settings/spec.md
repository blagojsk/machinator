# Runtime settings

## Purpose

Runtime settings are what an application's compose services are allowed to be: per compose service, a health
check, a restart policy, CPU and memory limits, published ports, volumes, labels, and any other compose key. This
capability covers how they are stored, validated and rendered into a compose override on every deploy without the
repository's own compose file ever being touched.

## Requirements

### Requirement: Runtime settings live on the application and are shaped per compose service

Runtime settings SHALL live in `applications.settings`, a `jsonb` column of its own — `model.RuntimeSettings`,
shaped `{"services": {"<service>": {…}}}`. A deploy SHALL render them into **one compose override**,
`machinator.settings.yml`, written beside the compose file and passed as another `-f` on every compose call. The
repository's own compose file SHALL never be edited, and a setting that is removed SHALL disappear from the host
with the next deploy, which rewrites the override or deletes it.

#### Scenario: A setting is removed
- **WHEN** a service's runtime setting is removed from an application
- **THEN** the next deploy rewrites or deletes `machinator.settings.yml` so that setting disappears from the
  host, and the repository's own compose file is never edited

### Requirement: Each settings field renders to a fixed compose key and is refused unless it validates

Each field SHALL render to the compose key shown for it, and SHALL be refused unless the value satisfies the
condition shown for it.

| Field | Compose key | Refused unless |
|---|---|---|
| `healthcheck` | `healthcheck` | `test` is an argv of at least one element whose first is a program, not `CMD`, `CMD-SHELL` or `NONE`; interval, timeout and retries are not negative |
| `restart` | `restart` | `always`, `unless-stopped`, `on-failure` or `no` |
| `cpus` | `cpus` | a number between 0 and 1024 |
| `memory` | `mem_limit` | bytes |
| `ports` | `ports` | `host:container`, optionally `/tcp` or `/udp`, each side 1 to 65535 |
| `volumes` | `volumes` | `source:/container/path` with an optional `:ro` or `:rw`; the source is an absolute path or a volume name |
| `labels` | `labels` | the key is a label name and the value carries no newline |
| `extra` | whatever it names | a compose key the schema does not already write |

#### Scenario: A restart policy outside the allowed set
- **WHEN** a `restart` value other than `always`, `unless-stopped`, `on-failure` or `no` is submitted
- **THEN** it is refused

#### Scenario: A port outside the valid range
- **WHEN** a `ports` entry names a host or container port outside 1 to 65535
- **THEN** it is refused

### Requirement: A health check is an argv and never a shell string

A health check SHALL reach the host as compose's `["CMD", …]` form, so nothing in it is word-split or expanded by
a shell that was never started; a caller who wants a pipeline SHALL put a program in the image that has one.

#### Scenario: A caller wants a shell pipeline as a health check
- **WHEN** an operator wants a health check that runs a shell pipeline
- **THEN** the pipeline must be a program built into the image, because the health check itself reaches the host
  only as an argv, never a shell string

### Requirement: `extra` is rendered last and may not name a key the schema already models

`extra` SHALL be written last and SHALL NOT name a key the schema already models, because two writers of one key
would make the file's meaning depend on the renderer's order rather than on something a person decided. Its
values SHALL be rendered as JSON, which is valid YAML.

#### Scenario: `extra` names a key the schema already writes
- **WHEN** `extra` names a compose key such as `restart` that the schema already models
- **THEN** it is refused

### Requirement: A named volume is declared at the top level, and an empty service is skipped

A named volume SHALL be declared at the top level of the override as well as mounted, because compose refuses a
file that mounts a volume nothing defines. A service named with nothing set SHALL be skipped, because an override
saying only `web:` is a service mapped to null, which compose refuses.

#### Scenario: A named volume is mounted
- **WHEN** a service's `volumes` entry names a named volume rather than an absolute path
- **THEN** the override declares that volume at the top level in addition to mounting it

#### Scenario: A service has no settings at all
- **WHEN** a service in `applications.settings` has no fields set
- **THEN** it is skipped in the rendered override rather than being written as `<service>:` mapped to null

### Requirement: Every value is validated twice, and a value that cannot be rendered is rejected, never sanitised

Every value SHALL be validated in `model` before it is stored and again before it is rendered, and the API, the
tool and the CLI SHALL answer **400** — or its equivalent — for one that could not be rendered. A value that fails
validation SHALL be rejected, never sanitised.

#### Scenario: An invalid setting is submitted through the API
- **WHEN** a settings value that fails validation is submitted through the API
- **THEN** the API answers 400 and the value is rejected, never silently corrected

### Requirement: The settings column has exactly one writer

`UpdateApplication`, the wholesale `PUT` on an application, SHALL NOT touch `applications.settings`, so a body
written before settings existed cannot quietly erase what an application's containers are limited to.
`PUT …/applications/{app}/settings` SHALL be the write, and it SHALL replace the whole object.

#### Scenario: A wholesale application update is submitted
- **WHEN** `UpdateApplication` is called with a body that predates runtime settings
- **THEN** `applications.settings` is left untouched

#### Scenario: The settings endpoint is called
- **WHEN** `PUT …/applications/{app}/settings` is called
- **THEN** it replaces the whole `applications.settings` object

### Requirement: Reading runtime settings means reading the application

Runtime settings SHALL travel on the application: reading an application through the API, MCP, the CLI or the
dashboard SHALL include its runtime settings.

#### Scenario: An application is read through any interface
- **WHEN** an application is read through the API, MCP, the CLI or the dashboard
- **THEN** its runtime settings travel with it

### Requirement: The deploy payload's `settings` key is additive, so older agents keep working

The deploy payload SHALL gain `settings` as an added key, so an agent that predates it SHALL deploy exactly as it
did, with no override at all.

#### Scenario: An agent predating runtime settings receives a deploy
- **WHEN** a deploy payload carrying `settings` reaches an agent built before that key existed
- **THEN** the agent deploys exactly as it did before, applying no override

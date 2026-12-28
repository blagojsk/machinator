# machinator — repository rules

Application monitoring for a VPS fleet — one binary that is the hub, the agent, and the MCP endpoint AI agents talk
to — **built so an AI operator can do anything a person can through it, and nothing a person cannot.**

## Never, at all

**Never store a token or a host secret in clear.** Store its SHA-256; show the secret once, when it is created.

**Never perform an action — anything that changes a host or the hub's configuration — without the `act` scope**, and
never without writing an `action` event that names the actor.

**Never add an endpoint or a tool that runs an arbitrary command on a host.** The constants in `model.CommandKind`
are the whole vocabulary; a new one is a new constant, a new agent handler, and an archived change that shipped it.

**Never open an inbound port on an agent.** The agent only ever connects out to the hub.

**Never pass a caller-supplied string to a shell.** Arguments go to `exec.Command` as separate values, and a unit or
container name is rejected by `model.ValidName` before it is used — rejected, never sanitised.

## Never, unless explicitly asked

- Commit, push, or tag. A release or deploy is production: it needs the operator's go-ahead for that action.
- Mark a pull request ready. Each branch has a pull request for transparency only; marking it ready asks for the
  owner's green light (`.claude/rules/gates.md`).
- Modify `go.mod`, or add a migration. The three dependencies on record — `pgx`, the MCP Go SDK and
  `golang.org/x/crypto` for SSH mode — are the whole list: Docker is spoken to with `net/http` over its socket
  and systemd through its own CLI on purpose, and HTMX and uPlot are the dashboard's whole front-end toolkit.

# Working rules

- Never two `go test` runs in one tree outside `make check`: the fixture's PostgreSQL is shared.

# The agent

- `systemctl`, `journalctl` and the Docker socket are reached from `internal/collect` and nowhere else.
- A restart's output is the tool's combined stdout and stderr.

# The hub

- `Service` is the only door to the store for the API, MCP and the dashboard. Handlers and tools are thin: parse,
  call, encode.

# The store

- The hub applies pending migrations when it starts, an exception to `.claude/rules/go.md`: a hub installed by hand has
  no deploy script that runs `hub migrate` first.
- `last_used` on a token moves only when what is stored is older than five minutes: a credential used in a loop must
  not put a row write on every call.

# Tenancy

- The platform operator is `ADMIN` everywhere — table, type and paths alike.

# The API and the MCP server

- The endpoint path is spelled where it is mounted and nowhere else.

# Payments

- **The Java payments adapter (`payments-core`, `payments-agentaos`) is the wire reference, and it is read from here,
  never modified from here.** A wire change is made there first and mirrored here, never here alone.
- **A webhook body carries customer data:** log it deliberately or not at all.

# Testing

- Tests are table-driven with `t.Run`; fixtures live under `testdata/` next to the test; temporary state comes from
  `t.TempDir` and `t.Setenv`; a database comes from `storetest.Open(t)` — a fresh one per test on the fixture's
  PostgreSQL — never a path under `~` or `/var`, never a real database.

# Versioning

- The version is Go's VCS stamp, read in `internal/cli` with `debug.ReadBuildInfo`: never set it with `-X` or by
  hand. A release answers its tag without the `v`, and fails unless `go version -m` shows the tag, its commit, a
  clean tree and `-trimpath` (`.github/scripts/check-build-info.sh`).

# Style

**A change is proposed before it is built** (`openspec new change <name>` or `/opsx:propose`: a proposal, delta specs
and tasks).

**Go.** Every exported identifier has a doc comment that starts with its name. One
name per concept, all the way down: *host* (a machine), *unit* (a systemd service), *container* (Docker), *check* (an
HTTP probe), *event*, *token*, *organization* — never server, node, probe, monitor, tenant, or service for anything
but systemd's. Everything takes its streams, its config and its clock as parameters and logs through `log/slog`
with the handler `internal/cli` installs; `os.Stdin`, `os.Stdout`, `os.Stderr` and `os.Exit` appear in `main.go`
and `internal/cli` only.

# Before a commit or a suggestion

```bash
# every gate, in the background; read its exit code
mkdir -p logs && make check > logs/check.log 2>&1
```

`make quick` runs the quick part alone and stops before the heavy part. `deploy/install_test.sh` is not in
`make check`: it needs an OrbStack machine named `ubuntu`.

- `openspec/config.yaml` carries the context and per-artifact rules the opsx skills read.
- **`-count=1` is what makes a package run evidence.** Without it a cached `ok` from before the change is reported as
  if the tests had run.
- **Drive a hub and an agent against a scratch database**, never against a real one. The test fixture's
  PostgreSQL is already running after `go test`:

  ```bash
  go build -o /tmp/machinator . && docker exec machinator-test-postgres createdb -U postgres scratch
  export MACHINATOR_DATABASE_URL='postgres://postgres:machinator@127.0.0.1:55432/scratch?sslmode=disable'
  /tmp/machinator user add --email you@example.com --role owner   # prints a password once
  /tmp/machinator host add dev                                    # prints the host token once
  /tmp/machinator hub &
  MACHINATOR_AGENT_TOKEN=<token> /tmp/machinator agent --hub http://127.0.0.1:8080
  ```

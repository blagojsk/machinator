## Line and order

Section 1 is built on a `feat/` branch and passes its own milestone with the full gate; it is a `feat`, so its merge
cuts a release. `design.md` holds the decisions.

Rules the build must keep: no secret in an argument, a file on the owner's machine or any output; POSIX `sh` in
`install.sh`, whose unit heredoc stays byte-identical to `deploy/machinator-agent.service`; no new `model.CommandKind`,
no change to `go.mod`, no migration; SQL in `internal/hub/store` only; a unit name is refused by `model.ValidName`,
never sanitised; the agent's user is in the `docker` group on no host and in no test; tests table-driven with `t.Run`, a
database from `storetest.Open(t)`; never two `go test` runs in one tree; lines at most 120 characters and comments
sparing. Nothing in section 1 connects to a host.

## 1. Repository tasks

- [x] 1.1 `internal/agent` and `internal/cli/agent.go`: `--act-units` / `MACHINATOR_AGENT_ACT_UNITS`, parsed and refused
      as the `agent` and `configuration` deltas say; `refuseMonitorOnly` lets `restart_unit`, `start_unit` and
      `stop_unit` through for a named unit and nothing else. Verified by an `internal/agent` table test that walks every
      `model.CommandKind` constant through the queued and the streaming path with a list set, asserting one result each
      and that only the three kinds on a named unit reach the collector; and by `internal/cli` `Run` tests for a glob, a
      name without `.service`, an invalid name and the list without the switch, each a usage error naming the value.
- [x] 1.2 `internal/cli/manage.go`, `internal/hub/hub.go` and `internal/hub/store/hosts.go`: `host add --check` and
      `host rotate`, as the `cli` delta says, the rotation one `UPDATE` of `hosts.token_hash` scoped by organization,
      made through a `hub.Service` method that writes the `action` event with `operatorActor()`, as
      `SetOrganizationPlan` does. Verified by `internal/cli` `Run` tests on `storetest.Open`: `--check` on a free name,
      a taken name and a full plan with limits enforced, each leaving `host list` unchanged and printing no token, and
      `--check` with `--ssh` a usage error; `rotate` printing a token once and leaving one `action` event that names the
      actor and holds neither the token nor its hash, a failed rotation leaving none; an unknown host, another
      organization's host and an SSH host; and by an `internal/hub` `httptest` case in which a report with the old token
      is answered 401 and one with the new token is accepted, the host's id unchanged.
- [x] 1.3 `deploy/install.sh agent`: `--no-start`, and the agent token optional in `--token` and `--env-file` as the
      `agent` delta says, with the token choice in one function, `resolve_agent_token CONFIG_DIR TOKEN NO_START`; the
      usage text names both. Verified by a new `deploy/install_token_test.sh`, run by `make install-check` the way
      `install_binary_test.sh` is: the function extracted and run under `set -eu` over a table (a token given, a token
      kept from a file, no file with and without `--no-start`, a file with an empty value, an `--env-file` that holds
      only `MACHINATOR_GITHUB_TOKEN`), asserting the value written, exit 2 with
      `no agent token: give --token or MACHINATOR_AGENT_TOKEN in --env-file; <dir>/agent.env holds none`, and that no
      case prints the token; the function replaces the `--token or --env-file is required` check of `install.sh`; and by
      `shellcheck` in `make ops`.
- [x] 1.4 `deploy/install.sh agent`: `--user NAME` and `--act-units LIST`, as the `agent` delta says: the user, the unit
      lines rewritten by `write_agent_unit`, `MACHINATOR_AGENT_STATE_DIR`, `agent.env` `0640 root:NAME`, the polkit rule
      file written or removed; `deploy/agent.env.example` gains the two variables. Verified by a new
      `deploy/install_unit_test.sh` in `make install-check`: `write_agent_unit` and the rule writer extracted and run
      into a scratch directory, asserting that without `--user` the unit equals `deploy/machinator-agent.service` byte
      for byte, that with it, once with `--docker none` and once with `--docker-proxy`, the unit has `User=`, `Group=`,
      `SupplementaryGroups=systemd-journal`, `ReadWritePaths=/run/dbus/system_bus_socket`, `StateDirectory=NAME` and no
      line naming root, `docker.service` or `/var/run/docker.sock`, and that the rule names exactly the listed units and
      the three verbs; and by the argument table (`--user` without `--monitor-only`, with neither `--docker none` nor
      `--docker-proxy`, with `--docker /var/run/docker.sock`, `--act-units` without `--user`, a glob in `--act-units`),
      each exit 2 with nothing written; `--act-units` with a stub `pkaction` answering 0.105, and with no `rules.d`
      directory, each exit 1 with `--act-units needs polkit 0.106 or later` and nothing written; and a `--user` install
      without `--act-units` over a scratch root that holds the rule file, which removes it.
- [x] 1.6 `deploy/install_test.sh` gains the cases of the `agent` delta's new scenarios; `README.md`'s install section
      says how a watched host is installed under its own user and upgraded without its token. Verified by `shellcheck`
      in `make ops` and by 1.7.
- [x] 1.7 On a fresh OrbStack machine made for this branch and deleted afterwards, Ubuntu 24.04, with a scratch
      hub on the test fixture's PostgreSQL, `update-notifier-common` installed and `/run/reboot-required` touched
      before the agent starts, so there is an update state to save. `deploy/install_test.sh` passes with the new
      cases. An agent installed with `--user machinator-agent --no-start`, given its token through the script's
      own remote command, then started, shows online with unit rows, timer rows, host metrics and an OS-update
      state, `os-updates.json` appears in `/var/lib/machinator-agent` owned by `machinator-agent`, and `unit_logs`
      for an allowlisted unit returns its journal. With `--act-units` naming one scratch unit, `restart_unit` for
      it succeeds through the hub; as that user on the machine, `systemctl restart` of another unit,
      `systemctl enable` of the named one, and the named unit's restart by a second unprivileged user are each
      refused. With Docker installed on the machine and two scratch containers running, one of them started with a
      variable `MACHINATOR_PROOF=secret-value`: an install with `--docker-proxy`, then the script's `proxy`
      command, shows `200`, `403` and the refusal of Docker's own socket; the started agent shows both containers
      on the scratch hub with their samples, and `container_logs` returns a container's log; `restart_container`
      through the hub is answered `refused: this agent is monitor-only` and the container's start time is
      unchanged; as `machinator-agent` on the machine, `curl` on the proxy's socket for a restart, an exec,
      `/containers/NAME/archive`, `/images/json`, `/volumes`, `/networks` and `/info` is answered `403` each,
      neither an inspect answer nor the list holds `secret-value`, the container having it in its environment and
      in its command line, and `/var/run/docker.sock` is refused; a third unprivileged user cannot open the
      proxy's socket; `id -nG` of both users names no `docker`; with `machinator-agent` added to `docker` for one
      check, the script's `proxy` command exits 1 naming the groups, and the user is taken out again; with the
      proxy's binary replaced by `/bin/false`, `machinator-docker-proxy.service` ends `failed` and the scratch hub
      records `unit_failed` for it; and with `MACHINATOR_AGENT_DOCKER` hand-edited to `/var/run/docker.sock` and
      the agent run as root for this one check, its report carries `docker` `false` and Docker's daemon, run with
      debug logging for this check, logs the ping and no other request.
      `systemd-run --pipe --wait --quiet --collect -p User=… -p EnvironmentFile=…` runs `host add` and its output
      arrives on the pipe. `systemd-run --unit=machinator-alert-test-backup /bin/false` leaves the unit `failed`,
      the scratch hub records `unit_failed` for it, and `systemctl reset-failed` records `unit_recovered`; a
      transient `machinator-alert-test.timer` listed with `=1m` records `unit_failed` with `(missed)`. Neither the
      host token nor a `user add` password run through the `hub` verb appears in `journalctl` or in the transient
      unit's status. Verified by reading the scratch hub's events and by a grep of the machine's whole journal for
      both values; the systemd and polkit versions and what was seen are written under this task.
      Done 2026-12-26 on Ubuntu 24.04.5 with systemd 255 and polkit 124, driven by the owner's enrolment script over
      ssh. Every case above was seen, with these differences: the proxy's program was replaced by a drop-in that runs
      `/bin/false`; the hub's API does not show a report's `docker` value, so that case is the agent's warning and
      Docker's log of `/_ping` and nothing else; and `deploy/install_test.sh` passed with 56 checks. It found three
      faults, fixed here: a proxy that ends at once was restarted for ever and never became `failed` (now a start limit,
      `failed` and reported after 27 seconds), a watched host was warned about tools only a deploy needs, and
      `install_test.sh` could miss its machine when it was first in the list.
- [x] 1.8 The review of the code branch at its milestone (`.claude/rules/gates.md`); the plan's own round was folded in
      before. Verified by the rounds recorded on pull request #9, which cannot merge without them.
- [x] 1.9 `internal/collect/docker.go`, `internal/cli/agent.go` and `deploy/agent.env.example`: `--docker-read-only` /
      `MACHINATOR_AGENT_DOCKER_READ_ONLY`, as the `configuration` delta says: the header
      `Machinator-Docker-Proxy: read-only` is asked of the ping inside `collect.Docker`'s one request function when the
      switch is set, so `Available`, `Containers`, `Stats`, `Exit`, `Logs` and `Tail` are all held by it, and the switch
      without monitor-only is a usage error. Verified by an `internal/collect` table test against an `httptest` server
      that records every request: a ping with the header makes `Containers` and `Stats` run; a ping answering `200`
      without it, which is what Docker's own socket does, leaves `Available` false, and `Containers`, `Stats`, `Exit`,
      `Logs` and `Tail`, each called directly with no `Available` before it, return an error with the recorded requests
      pings alone; a server that sends the header and then stops sending it is used and then not; by an `internal/agent`
      test in which such a Docker gives a report with `docker` false and no container and `container_logs` and
      `stream_container_logs`, one `t.Run` each, the error `docker not available`, with no request recorded beyond
      pings, and one warning naming the socket logged when the header goes missing, none on the reports after it, and
      one more when it returns; and by an `internal/cli` `Run` test for the switch without
      `MACHINATOR_AGENT_MONITOR_ONLY`, a usage error naming it.
- [x] 1.10 A new `internal/dockerproxy` and `machinator docker-proxy` in `internal/cli`, as the `agent`, `cli` and
      `configuration` deltas say: the allowlist as one table, the listener taken from systemd's passed socket, standard
      library only; in `internal/collect`, the one function that sends the proxy's request to Docker's socket over
      `collect.UnixSocket`, and the two that cut a list and an inspect answer to `dockerContainer` and `dockerInspect`,
      so `internal/dockerproxy` never names or dials the socket; the usage text and `README.md` name the subcommand.
      Verified by an `internal/dockerproxy` table test against an `httptest` upstream that records every request: each
      of the five rows is passed on with its status and body; each refusal of the delta, one `t.Run` apiece, is answered
      `403` with the stated body and records nothing upstream: `POST` restart, start, stop, kill, create and exec,
      `DELETE` of a container, `PUT` archive, `HEAD` ping, `GET` archive, export, top, attach, `/exec/ID/json`,
      `/images/json`, `/volumes`, `/networks`, `/secrets`, `/swarm`, `/events`, `/info`, `/version`, a versioned path, a
      `REF` holding `/` or `..`, a query key outside its row, a query key given twice, stats with `stream=true`, with no
      query and with `one-shot=true` alone, and a `GET` with an `Upgrade` header; a request body is never forwarded; an
      inspect answer holding a different sentinel secret in each of `Config.Env`, `Config.Cmd`, `Config.Entrypoint`,
      `Config.Healthcheck.Test`, `Config.Labels`, `Args`, `Path` and `State.Health.Log`, and a list answer holding one
      in `Command` and `Mounts`, arrive with the four and the eight fields the delta names and no sentinel, the test
      failing on any key outside those; a list element's `Labels` arrive unchanged; an answer that does not decode, and
      an upstream nothing listens on, are each answered `502`; each refusal logs one line holding its method and path
      and no query, header or body; a followed log's first line arrives before the upstream closes. By a test that runs
      the real `collect.Docker` with the read-only switch through the proxy to a fake daemon and gets containers,
      samples and a log, so an endpoint the collector gains later fails here. And by `internal/cli` `Run` tests: with no
      passed socket, with `LISTEN_FDS=2`, with a `LISTEN_PID` that is not the process's own, and with a TCP listener
      passed, each exit 2 and `docker-proxy needs one unix socket from systemd`; an extra argument and a relative
      `--upstream`, each a usage error. And by a test in `internal/dockerproxy` that reads the package's own imports and
      source and fails if it names `docker.sock` or calls a dial, which keeps the rule that only `internal/collect`
      reaches the socket.
- [x] 1.11 `deploy/install.sh agent --docker-proxy`, as the `agent` delta says: the user `machinator-docker-proxy`, the
      two unit files, the two `agent.env` lines, the agent unit's `ReadWritePaths` and `After=` lines, nothing enabled
      or started, and their removal by an install without the flag; the usage text names the flag. Verified in
      `deploy/install_unit_test.sh`: the two unit writers extracted and run into a scratch directory, the files compared
      byte for byte with the text in the `agent` delta, `NAME` and `BIN` filled in; the agent unit with the flag holding
      `ReadWritePaths=/run/dbus/system_bus_socket -/run/machinator-docker-proxy.sock`,
      `After=machinator-docker-proxy.socket` and no `docker.service` or `/var/run/docker.sock`; `agent.env` holding
      `MACHINATOR_AGENT_DOCKER=/run/machinator-docker-proxy.sock` and `MACHINATOR_AGENT_DOCKER_READ_ONLY=true` with the
      flag, and an empty `MACHINATOR_AGENT_DOCKER` and no read-only line with `--docker none`; the argument table
      (`--docker-proxy` without `--user`, with `--docker none`, with `--docker /var/run/docker.sock`), each exit 2 with
      nothing written; a stub `getent` with no group `docker`, and a scratch root with no Docker socket, each exit 1
      with the delta's message and nothing written; stub `usermod` and `gpasswd` that fail the test if called, so
      neither user is ever put in `docker`; a stub `systemctl` that records its calls, showing no `enable`, `start` or
      `restart` of either proxy unit with the flag, and `disable --now` of both followed by the removal of both files
      without it.

## 2. Ritual and archive

- [x] 2.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`, through
      `mkdir -p logs && make check > logs/check.log 2>&1`, its exit code read. No tool is added, so there is no
      tool recount. Verified by the gate record on pull request #9, which cannot merge without it.
- [x] 2.2 Archive in the commit that ships section 1, and read the merged `agent`, `cli` and `configuration` specs
      once. Verified by `openspec validate --all --strict --no-interactive`.

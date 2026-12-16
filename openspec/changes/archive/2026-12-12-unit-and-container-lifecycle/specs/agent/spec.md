## MODIFIED Requirements

### Requirement: The agent executes a fixed vocabulary of command kinds

The agent SHALL support exactly the following command kinds and SHALL run exactly what each names:

| Kind | What runs |
|---|---|
| `restart_unit` | `systemctl restart <unit>` |
| `start_unit` | `systemctl start <unit>` |
| `stop_unit` | `systemctl stop <unit>`, which does not disable the unit: an enabled one comes back at the next boot |
| `enable_unit` | `systemctl enable <unit>`, which does not start it now |
| `disable_unit` | `systemctl disable <unit>`, which does not stop a unit that is running |
| `unit_logs` | `journalctl -u <unit> [--since <value>] -n <lines> --no-pager -o short-iso`, then `match` filters in Go |
| `restart_container` | `POST /containers/<id-or-name>/restart` |
| `start_container` | `POST /containers/<id-or-name>/start`; Docker's 304, the container already running, is success |
| `stop_container` | `POST /containers/<id-or-name>/stop?t=10`; Docker's 304, the container already stopped, is success |
| `container_logs` | `GET /containers/<id-or-name>/logs?stdout=1&stderr=1&tail=<lines>[&since=<unix-seconds>]`, de-multiplexed, then `match` filters in Go |
| `deploy_application` | `git clone`/`fetch`, a `.env` at 0600, then `docker compose pull` and `up -d --remove-orphans` — see the `deploys` spec |
| `rollback_application` | the same, over `machinator.rollback.yml` pinning each service to a recorded digest, and no pull |
| `build_application` | clones, builds and `docker push`es the image to the application's registry on a dedicated build host, brings nothing up, and answers with the commit and the pushed digest — see the `build-packs` spec |
| `configure_proxy` | the host's whole route set rendered to a Caddyfile, and one `machinator-proxy` container run or reloaded — see the `proxy` spec |
| `configure_tunnel` | one connection held open outwards so a host with no public address is still reached: a `cloudflared` container, or an SSH reverse tunnel this process holds to a relay — see the `tunnels` spec |
| `configure_relay` | the whole `authorized_keys` of the `machinator-relay` user on a host that relays for others, written from the keys the hub sent |
| `backup_database` | a `docker exec` dump per engine, gzip-compressed and PUT to S3-compatible storage — see the `databases` spec |
| `restore_database` | the same in reverse, into a scratch container of the same engine first and the real one only if `verify` is `false` |
| `docker_prune` | one or more of `POST /images/prune?filters={"dangling":{"false":true}}` (every unused image, not only dangling ones), `POST /containers/prune`, `POST /volumes/prune` (unused volumes only — no `all` filter, the older, safer form every API version answers the same way), `POST /build/prune`, in that order for a Target of `all`; result output is the bytes reclaimed per kind, one kind's failure never stopping the rest |
| `self_update` | `GET /api/agent/release/{version}/{arch}` from the hub, verified, swapped in for the running binary, then the agent exits |
| `run_application_task` | `docker compose -p <project> -f <compose file> [-f the settings override] exec -T <service> <argv…>` in the deploy's own checkout, the argv taken from the task the hub sends — see the `scheduled-tasks` spec |
| `stream_unit_logs` | the same `journalctl` line with `-f`, each line written to the command's stream as it arrives |
| `stream_container_logs` | the same Docker logs call with `follow=1`, de-multiplexed and written to the command's stream as it arrives |
| `open_terminal` | `script -qfc /bin/sh /dev/null` for a pty on the host, or a Docker exec with a TTY inside a container, its output written to the command's stream and its input read from the request described below — see the `web-terminal` spec |

#### Scenario: docker_prune runs with a Target of all and one kind fails
- **WHEN** `docker_prune` runs with a Target of `all` and the images prune fails
- **THEN** the containers, volumes and build-cache prunes still run in order
- **AND** the result reports the bytes reclaimed per kind

#### Scenario: build_application runs on a dedicated build host
- **WHEN** a `build_application` command runs on a host named as an application's build host
- **THEN** that host clones, builds and pushes the image to the application's registry
- **AND** the result carries the commit and the pushed digest, and nothing is brought up on that host

#### Scenario: A unit is stopped but not disabled
- **WHEN** `stop_unit` stops a unit that is enabled and the host later reboots
- **THEN** the unit starts again, because `stop_unit` runs `systemctl stop` alone
- **AND** keeping it down at the next boot takes `disable_unit` as well

#### Scenario: A container lifecycle verb finds the container already in the state asked for
- **WHEN** `start_container` or `stop_container` runs and Docker answers 304 rather than 204
- **THEN** the result's `ok` is `true`, since a verb that had nothing to change is not a failure

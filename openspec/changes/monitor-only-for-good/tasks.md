## 1. The agent

- [ ] 1.1 `CommandKind.ReadOnly` names the four log kinds. Verified by a walk over every kind in `internal/model`.
- [ ] 1.2 Every other kind is refused on the queued and the streaming path, with the sentence unchanged. Verified by a
      walk over every kind through both paths in `internal/agent`.
- [ ] 1.3 The agent starts with every legacy flag and variable, a malformed one too, warns once and refuses a restart.
      Verified in `internal/cli` with an agent against a fake hub.
- [ ] 1.4 No relay tunnel is reopened, and an update in progress is still confirmed. Verified in `internal/cli` and
      `internal/agent`.

## 2. The hub

- [ ] 2.1 The broker refuses every other kind where a command is made and where it is queued. Verified by a walk over
      every kind, and by a scan that pins `model.Command{` to the broker.
- [ ] 2.2 No loop acts, at start or on a tick, and a report configures no engine. Verified by a hub run with everything
      due: no command, no changed row, no event, no error.
- [ ] 2.3 Every acting `Service` method refuses first: no row, no event, no provider call. Verified by a table of them
      against an empty queue and providers that count their calls.
- [ ] 2.4 SSH mode refuses as an agent does. Verified in `internal/hub/sshmode`.

## 3. The doors

- [ ] 3.1 Each acting route answers 403 with the sentence, after scope, and both webhooks before any lookup. Verified
      with `httptest`.
- [ ] 3.2 Each acting tool answers the sentence, after scope, and stays listed. Verified with the in-memory transport.
- [ ] 3.3 The dashboard shows the sentence. Verified by a web test and in a browser against a scratch hub.
- [ ] 3.4 The CLI refuses before it writes. Verified through `Run` against a database.

## 4. What a host installs

- [ ] 4.1 `install.sh`, the unit and `agent.env.example` install a monitoring agent, ignore `--act-units` and remove an
      earlier polkit rule. Verified by `deploy/install_unit_test.sh` and `make install-check`.
- [ ] 4.2 README and the site say what machinator does now. Verified by reading both, and by `make site-check`.

## 5. The ritual

- [ ] 5.1 `make check`, which holds gofmt, vet, staticcheck, the race tests, `install-check` and
      `openspec validate --all --strict --no-interactive`.
- [ ] 5.2 An older agent against this hub and this agent against an older hub: both report, both serve logs, neither
      restarts anything. Verified by hand against a scratch database.
- [ ] 5.3 `go.mod` and `internal/hub/store/migrations` are unchanged. Verified by the diff.

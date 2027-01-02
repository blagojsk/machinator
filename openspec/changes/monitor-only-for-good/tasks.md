## 1. The agent

- [x] 1.1 `CommandKind.ReadOnly` names the four log kinds. Verified by a walk over every kind in `internal/model`.
- [x] 1.2 Every other kind is refused on the queued and the streaming path, with the sentence unchanged. Verified by a
      walk over every kind through both paths in `internal/agent`.
- [x] 1.3 The agent starts with every legacy flag and variable, a malformed one too, warns once and refuses a restart.
      Verified in `internal/cli` with an agent against a fake hub.
- [x] 1.4 No relay tunnel is reopened, and an update in progress is still confirmed. Verified in `internal/cli` and
      `internal/agent`.

## 2. The hub

- [x] 2.1 The broker refuses every other kind where a command is made and where it is queued. Verified by a walk over
      every kind, and by a scan of the syntax tree that pins a filled `model.Command` literal to the broker (F8, F59).
- [x] 2.2 The acting loops and their code are gone, and a report configures no engine. Verified by a hub run with every
      schedule due: no command, no changed row, no event, no error; and by staticcheck (F4, F57).
- [x] 2.3 What was under way is failed when the hub starts, once. Verified with a deployment queued and one running, and
      a run approved and one running (F5, F56).
- [x] 2.4 Every acting `Service` method refuses after role and reach and before anything else. Verified by a table of
      them against an empty queue and providers that count their calls, and by a viewer, a restricted token and another
      organization, who get what they got (F3, F54).
- [x] 2.5 Removing a project, an environment or an application calls no provider and queues nothing. Verified with a
      domain on a tunnelled host (F1, F51).
- [x] 2.6 SSH mode refuses as an agent does. Verified in `internal/hub/sshmode`.

## 3. The doors

- [x] 3.1 Each acting route answers 403 with the sentence, and both webhooks before any lookup. Verified with `httptest`
      by a walk over every act route of the API's table, each named as refused or kept (F55).
- [x] 3.2 Each acting tool answers the sentence and stays listed. Verified the same way over the catalogue.
- [x] 3.3 The dashboard shows the sentence and says that engines are not sampled (F2, F52). Verified by web tests and in
      a browser against a scratch hub.
- [x] 3.4 The CLI refuses before it writes or calls a provider, and says what a removal leaves. Verified through `Run`
      against a database and counting providers, `cloud server add` and `remove` among them (F53).
- [x] 3.5 `internal/e2e` drives a log command and a refused restart over the API and MCP, in place of its restarts,
      deploys and terminals (F9, F57). Verified by running it.

## 4. What a host installs

- [x] 4.1 `install.sh`, the unit and `agent.env.example` install a monitoring agent, ignore `--act-units` and `--relay`,
      and remove an earlier polkit rule (F7). Verified by `deploy/install_unit_test.sh` and `make install-check`.
- [x] 4.2 README and the site say what machinator does now, the order of an upgrade and how to roll an agent back (F6,
      F10, F58). Verified by reading both, and by `make site-check`.

## 5. The ritual

- [ ] 5.1 `make check`, which holds gofmt, vet, staticcheck, the race tests, `install-check` and
      `openspec validate --all --strict --no-interactive`.
- [x] 5.2 An older agent against this hub and this agent against an older hub: both report, both serve logs, neither
      restarts anything. Verified by hand against a scratch database.
- [x] 5.3 `go.mod` and `internal/hub/store/migrations` are unchanged. Verified by the diff.

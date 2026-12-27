# Contributing to machinator

Thanks for helping. Bugs and ideas go in [issues](https://github.com/blagojsk/machinator/issues); for anything larger
than a small fix, open an issue first so we can agree on the approach.

## Before you start

- [CLAUDE.md](CLAUDE.md) holds the repository rules, and `.claude/rules/` the process rules. They apply to people and
  AI agents alike.
- Behaviour is recorded in [openspec/specs](openspec/specs). A change to it is proposed first, in
  `openspec/changes/<name>/`, with a proposal, spec deltas and tasks.
- You need Go (the version in [go.mod](go.mod)), Docker, shellcheck, actionlint and the `openspec` CLI. See
  [Development](README.md#development).

## Making a change

1. Branch from `master`.
2. Add a test that fails without your change. Tests run against a real PostgreSQL; the store isn't mocked.
3. Run the gate and read its result:

   ```bash
   mkdir -p logs && make check > logs/check.log 2>&1; echo $?
   ```

   `make quick` runs the quick part alone. The gate runs gofmt, vet, staticcheck, the goreleaser, openspec and website
   checks, shell and workflow lint, a 120-column line check, the build, govulncheck and `go test -race` against a
   throwaway Postgres.
4. Use [conventional commits](https://www.conventionalcommits.org/) (`feat`, `fix`, `docs`, `ci`, …); they decide the
   next version.
5. Open a pull request that says what changed, why, and how you tested it.

## Ground rules

- Never store a token or a host secret in clear, and never add an endpoint or a tool that runs an arbitrary command on
  a host. The full list is in [CLAUDE.md](CLAUDE.md).
- A schema change is a new migration file. Applied migrations never change.
- No new dependencies without a reason written down in `CLAUDE.md`.
- Never commit secrets, dumps or personal data. Examples use `example.com` names.

# Go

## Toolchain

- A `go` line at the newest stable Go, with a pinned `toolchain` line. `GOTOOLCHAIN` stays `auto`, Go's default: the
  `toolchain` line is the minimum, downloaded when the installed Go is older.
- An app's release binaries: `CGO_ENABLED=0 go build -trimpath -ldflags '-s -w'`, from a clean checkout, for
  `linux/amd64` (and `arm64` where a host may need it), attached to the release with `SHA256SUMS`.
- The version comes from Go's VCS stamping (`debug.ReadBuildInfo`), not `-X`. The release job fails unless
  `go version -m` shows the tag, its commit and a clean tree.
- An app answers its version on `/version` or `/api/version`; the deploy checks it.

## Gate

- In each module's directory, `$(go env GOROOT)/bin/gofmt -l`, the module's toolchain's own, prints nothing (read
  its output, not its exit code), then `go vet`, then `staticcheck` and `govulncheck` at pinned versions, never added
  to `go.mod`: through `go run`, or, where the gate also analyses another `GOOS`, installed with `go install` into a
  gitignored tools directory and run once per target.
- `go test -race ./...`, which needs cgo: the machine running the gate has a C toolchain.
- `.gitattributes` sets `*.go`, `go.mod`, `go.sum` and `*.sh` to `eol=lf`.

## Code

- `context.Context` first on I/O. Wrap errors with `%w`, test them with `errors.Is`. Inject the clock.
- SQL is hand-written and parameterised, inside the store that owns the table.
- An app is a modular monolith: `cmd/<app>`, `internal/platform` (no business rules), `internal/modules/<name>`
  reached only through its `api.go`, `events.go` and `contract/`. Tests enforce module dependencies and table
  ownership.
- Refusals are typed errors written once by the HTTP layer: a code plus `details`, never a sentence; the client owns
  the text, and a cause never leaves the process. Another owner's resource the caller may not see is a 404, never a
  403; an action refused on a resource the caller can see is a 403 with its code.
- Secrets are compared in constant time (`hmac.Equal`, `crypto/subtle`).

## Migrations

- Embedded `NNNN_name.sql` files, one set per owner, applied in order by **a `migrate` subcommand of the same
  binary**. `serve` does not migrate. The deploy runs `migrate` as the service user, after the prod dump and before
  the swap (`standards/docs/deploy.md`).
- One advisory lock per run, one transaction per file, the ledger row written in the same transaction.
- Applied files are immutable and checked by SHA-256; a changed checksum refuses to run.
- Every migration guards itself (`IF NOT EXISTS`, `ON CONFLICT DO NOTHING`). Test-only seeds are their own set.
- Expand, then contract. The gate starts the previous release against a database the candidate has migrated, and fails
  if it does not serve.

## Tests

- Table-driven, against a real Postgres: one shared container, with a database per test package, removed with
  `docker rm -fv`.
  Fakes only at process boundaries. No live gateway: `httptest`, and assert the wire.
- Coverage floors only go up: apps 97% per module and 99% per domain package; libraries 90% per package. When a
  gate or a floor changes, show it failing on a deliberate violation.

## Dependencies

- `go.mod` holds an agreed set; each addition is written down with its reason, measured against "is this genuinely
  more than a few hundred lines of well-scoped Go?", not convenience.
- A library takes no consumer's domain types in any signature: no `User`, `Order` or `Listing`. A change that would be
  easier with one is the wrong change.

# Typed refusals

## Status

Built.

## Why

The routes whose requests can be refused answered 400 with the error's own text for every error no sentinel mapped
(issue #1). A store, database or network failure behind one of them reached the caller as a 400 carrying its cause.

## What changes

- Every refusal of the caller's input is typed: an existing sentinel, or `model.Refused` around the sentence as it
  was. A refusal never wraps a cause.
- What is neither a refusal nor a mapped sentinel is a logged 500, `internal error`, on these routes as on every
  other. A request to GitHub, a cloud provider or a tunnel provider that fails below HTTP is one of these.
- A name already taken that only the database's unique constraint catches -- renaming a project, an environment,
  an application or a runbook, and adding a runbook, a database or a storage target -- now says so instead of
  showing the PostgreSQL error.

## Impact

Statuses of refusals are unchanged, and so are their sentences, except the unique-constraint ones above. Those are
said in the store, so an MCP tool shows the same new sentence. The MCP and dashboard code is not changed: an MCP tool
and the dashboard's cloud form still show the text of an untyped failure.

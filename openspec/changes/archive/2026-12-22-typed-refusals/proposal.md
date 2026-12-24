# Typed refusals

## Status

Built.

## Why

The routes whose requests can be refused answered 400 with the error's own text for every error no sentinel mapped
(issue #1). A store, database or network failure behind one of them reached the caller as a 400 carrying its cause.

## What changes

- Every refusal of the caller's input is typed: an existing sentinel, or `model.Refused` around the sentence as it
  was. A refusal never wraps a cause. One function in `internal/hub` says what a refusal is, for the API, MCP and
  the dashboard.
- What is neither a refusal nor a mapped sentinel is a logged 500, `internal error`, on the API's routes, in the
  dashboard's cloud and status page forms and, as a protocol error, in MCP. A request that fails below HTTP is one.
- A provider's 429 or 5xx is a 502: a cloud provider's, a tunnel provider's and GitHub's. Only GitHub's other 4xx
  is a refusal.
- A preview poll records a refusal or an outage in its own words and any other failure in fixed ones.
- A name already taken that only the database's unique constraint catches now says so instead of showing the
  PostgreSQL error.

## Impact

Statuses of refusals of the caller's input are unchanged, and so are their sentences, except the unique-constraint
ones. A failure of the hub or of the network that was a 400 is now a 500, and a provider outage that was a 400 is a
502. An MCP refusal that was a protocol error is now a tool error.

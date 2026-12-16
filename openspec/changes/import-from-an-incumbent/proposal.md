## Status

Backlog since 2026-09-13, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on no one; it is sequenced after what it imports into is solid.

## Why

**What.** Read an existing platform's instance — its database and the labels on its containers — and recreate
its hosts, applications, databases and domains in machinator, with the agent installed on each host.

**Why it waits.** Everything it imports into must exist, and now does: the `projects`, `deploys`, `proxy`,
`databases` and `agent` specs carry the hosts, applications, databases, domains and agent installation an
import recreates. What is left is reading somebody else's instance, which is breadth and is worth doing once
what it imports into is solid.

## What Changes

- Adds a read of an existing platform's instance: its database and the labels on its containers.
- Adds recreation of that instance's hosts, applications, databases and domains in machinator.
- Adds installation of the agent on each host it imports.

## Capabilities

### New Capabilities

- `import`: reads an existing platform's instance and recreates its hosts, applications, databases and
  domains in machinator, with the agent installed on each host.

### Modified Capabilities

None.

## Prerequisites

none (Blagoj); the `projects`, `deploys`, `proxy`, `databases` and `agent` specs are all built, and they are
everything an import recreates into.

## Impact

Builds on `projects`, `deploys`, `proxy`, `databases` and `agent`.

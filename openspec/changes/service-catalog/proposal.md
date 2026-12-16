## Status

Backlog since 2026-09-13, not picked up: nothing in it is built (a keyword search of `internal/`, 2026-12-14). It waits
on no one; it is last on purpose.

## Why

**What.** One-click services from compose templates, the breadth the incumbents are known for.

**Why it waits.** Last on purpose: breadth is cheap to add once deploys, proxy and databases are solid, and
expensive to maintain before.

## What Changes

- Adds a service catalog: an operator deploys a service with one click.
- Each catalog service is defined by a compose template that the system deploys when the operator selects it.
- Aims for the breadth of one-click services the incumbent platforms are known for.

## Capabilities

### New Capabilities

- `service-catalog`: one-click deployment of services from a library of compose templates.

### Modified Capabilities

None.

## Prerequisites

none (Blagoj); the `deploys`, `proxy`, `build-packs` and `databases` specs are built.

## Impact

Builds on `deploys`, `proxy`, `build-packs` and `databases`.

// Package e2e drives the whole system in one process: a hub over a real
// store, its HTTP surface, and a real agent talking to it, wired exactly the
// way the CLI wires them and nothing more. It exists because no single
// package's own tests cross the seams this one is built to cross — a unit
// failing on a host has to survive a report, a diff, a stored event, a
// webhook, a restart issued through the API, and a tool call over MCP before
// this package is satisfied, and each of those seams belongs to a different
// package that otherwise tests it in isolation.
//
// Every collector is a fake: internal/collect reads the real /proc, systemd
// and Docker, and none of that is what this package means to prove. What it
// proves is that hub.Service, internal/hub/api, internal/hub/mcp,
// internal/hub/web, internal/hub/uptime, internal/hub/alert and
// internal/agent add up to the one system the specs describe, over real
// HTTP, with nothing stubbed out in between.
//
// The hosted mode has its own pass over the same wiring: a sign-up, a plan
// limit, a lapse that closes the API and the agent's door while leaving the
// dashboard open, and the reopening. Its payment provider is the one thing
// left out — internal/hub/api drives a really signed webhook, and there is no
// account to reach past it (the change verify-agentaos-adapter).
package e2e

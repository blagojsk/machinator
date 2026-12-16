## MODIFIED Requirements

### Requirement: The tool count is a fixed, recountable total
72 tools SHALL exist today, ten of them the AI operations reads, the threshold alert rule tools and the runbook
tools — see the `ai-operations` spec — four the deploy tools, four the proxy tools — see the `proxy` spec —
three the tunnel tools — see the `tunnels` spec — six the database and backup tools — see the `databases` spec —
two the git sources, two the registries, four the runtime settings and task tools, three the cloud provisioning
tools, one `update_agent`, self-update — see the `agent` spec — one, `get_organization`, present in both modes —
see the `hosted-mode` spec — one, `list_discovered_applications`, the read-only side of the
`discovered-applications` spec — and three the snooze tools, `list_snoozes`, `add_snooze` and `remove_snooze`.

#### Scenario: A recount matches the stated total
- **WHEN** the tools registered in the code are counted
- **THEN** the count is 72, matching this requirement's own breakdown by category

## ADDED Requirements

### Requirement: Snooze tools

In addition to the tool table, the MCP server SHALL offer:

| Tool | Scope | Input |
| --- | --- | --- |
| `list_snoozes` | read | — |
| `add_snooze` | act | `level` (`org`, `host` or `subject`), `host` (id or name, for `host` and `subject` except a check), `subject` (for `subject`), `mode` (`snooze` or `unsnooze`, default `snooze`), `until` (RFC 3339) or `for` (a Go duration), `reason`, `min_severity` |
| `remove_snooze` | act | `id` |

Each SHALL call the same `Service` method as its API route and return the same `Snooze`, `held` included, with
`held` `[]` when the snooze holds nothing; `remove_snooze` returns the removed `Snooze`. A snooze of another
organization SHALL answer not found.

#### Scenario: A host snooze by name
- **WHEN** `add_snooze` is called with `level` `host`, `host` `web-1` and `for` `2h`
- **THEN** a host snooze for that host until two hours from now is stored and returned

#### Scenario: An AI operator reads what is held
- **WHEN** `list_snoozes` is called while a host snooze holds an open `unit_failed` alert
- **THEN** that snooze's `held` lists the alert's `kind`, `host_id`, `subject`, `severity` and `opened_at`

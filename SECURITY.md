# Security

machinator holds host tokens, a secrets key and the means to restart units on a fleet, so access bugs matter.
Examples: acting on a host without the `act` scope, reading another organization's hosts or variables, a secret
stored or shown in clear, or an agent that accepts a command outside `model.CommandKind`.

## Reporting

Please report vulnerabilities privately through GitHub:
[Report a vulnerability](https://github.com/blagojsk/machinator/security/advisories/new). Don't open a public issue.

Include what you found, how to reproduce it, and the version or commit. You'll get an answer within a week. Once a
fix is released, the advisory is published with credit, unless you'd rather not be named.

## Supported versions

Only the latest release is supported.

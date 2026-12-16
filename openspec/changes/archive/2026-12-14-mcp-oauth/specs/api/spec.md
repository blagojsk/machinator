## MODIFIED Requirements

### Requirement: One credential per door, both ways, and every refusal is the same 401

The two lookups SHALL be separate functions and neither door SHALL ever call the other's: `/api/agent/*` resolves
its bearer token through `AuthenticateHost` alone, and everything else under `/api/*`, along with `/mcp`, resolves
it through `AuthenticateToken` alone. An API token presented as a host's, or a host token presented as a client's,
therefore SHALL NOT authenticate anything.

Every refusal SHALL be the same 401 with the same body, `{"error": "unauthorized"}` — a missing
`Authorization: Bearer` header, a malformed one, an unknown secret, and a secret meant for the other door are one
answer, because which half of it was wrong is not a caller's to learn. The one refusal that is not about the
credential at all is the lapsed subscription's 402, which authenticated perfectly well and is missing a payment.

`/mcp`'s 401 SHALL carry one header the others do not: a `WWW-Authenticate: Bearer` challenge naming where its
protected resource metadata lives — see the `mcp-oauth` spec — and it SHALL carry it only where
`MACHINATOR_HUB_PUBLIC_URL` is set. The body SHALL be the same `{"error": "unauthorized"}`, so the header adds
where to authenticate and says nothing about why this attempt failed. `/api/*` and `/api/agent/*` SHALL keep the
bare 401: neither is a protected resource a client negotiates for, and a challenge on the agent's door would
only invite a host to try something it cannot do.

#### Scenario: An API token is presented to an agent route
- **WHEN** a client presents a valid API token to a route under `/api/agent/*`
- **THEN** that route resolves it through the host lookup alone, finds no host
- **AND** the answer is 401 with the body `{"error": "unauthorized"}`

#### Scenario: A host token is presented to a client route or to /mcp
- **WHEN** a host presents its host token to a route under `/api/*` that is not `/api/agent/*`, or to `/mcp`
- **THEN** that door resolves it through the API-token lookup alone and answers 401

#### Scenario: A missing credential and a wrong one are indistinguishable
- **WHEN** a request carries no bearer header, a malformed one, or a secret nothing resolves
- **THEN** every one of them answers 401 with the body `{"error": "unauthorized"}`, saying no more than that

#### Scenario: Only /mcp's 401 carries a challenge
- **WHEN** an unauthenticated request reaches `/mcp` on a hub with `MACHINATOR_HUB_PUBLIC_URL` set, and
  another reaches a route under `/api/*`
- **THEN** the first answers 401 with a `WWW-Authenticate: Bearer` challenge and the same body
- **AND** the second answers 401 with no such header

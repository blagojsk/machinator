## MODIFIED Requirements

### Requirement: The release and version endpoints answer 400, 404 or 503
`GET /api/agent/release/{version}/{arch}` and `GET /api/releases` SHALL answer 400 for a version
`model.ValidVersion` refuses, 404 for one GitHub has no such release or asset for, and 503 when the hub was not
given `MACHINATOR_GITHUB_TOKEN` or `MACHINATOR_RELEASES_REPO` at all.

`GET /api/agent/release/{version}/{arch}` SHALL additionally take an optional `os` query parameter, `linux`
when it is absent, naming the operating system whose release asset is wanted; `linux` and `darwin` SHALL be
the accepted values and anything else SHALL be a 400. The parameter is added and nothing is renamed: an agent
that sends none is served exactly what it is served today.

#### Scenario: A misconfigured hub cannot serve releases
- **WHEN** the hub was started without `MACHINATOR_GITHUB_TOKEN` or `MACHINATOR_RELEASES_REPO`
- **THEN** `GET /api/releases` and `GET /api/agent/release/{version}/{arch}` answer 503

#### Scenario: A darwin agent asks for its own operating system's asset
- **WHEN** `GET /api/agent/release/{version}/{arch}?os=darwin` is requested for a released version
- **THEN** the hub streams that version's darwin asset for that architecture, with its SHA-256 in
  `X-Machinator-Sha256`

#### Scenario: An unknown operating system is refused
- **WHEN** `GET /api/agent/release/{version}/{arch}?os=windows` is requested
- **THEN** the hub answers 400

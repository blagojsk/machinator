## MODIFIED Requirements

### Requirement: Releases are listed and downloaded from GitHub through a cached interface

`internal/hub/release.Source` SHALL list the repository's releases through the GitHub API and SHALL download
one release's binary by asset id, verifying it against the release's own checksums file exactly as
`deploy/install.sh` does. Both the version list and an extracted binary SHALL be cached for ten minutes, so a
fleet of agents asking about the same release in the same window costs GitHub one call, not one per agent.
`GET /api/releases` and `GET /api/agent/release/{version}/{arch}` SHALL be `hub.Service` methods over a
`ReleaseSource` interface, so a test never has to reach GitHub to exercise either. `MACHINATOR_GITHUB_TOKEN`
SHALL be optional, needed only for a private repository or to lift GitHub's anonymous rate limit;
`MACHINATOR_RELEASES_REPO` defaults to `blagojsk/machinator`.

#### Scenario: A fleet of agents asks about the same release within the cache window
- **WHEN** many agents request the same release within ten minutes of each other
- **THEN** the hub calls GitHub once for that release, not once per agent

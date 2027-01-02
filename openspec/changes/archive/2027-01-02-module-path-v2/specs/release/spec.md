## ADDED Requirements

### Requirement: The gate refuses a major version that the module path does not carry

`make quick` SHALL take the version that a merge of the commit would release, or the one it is released in, from
`standards/scripts/next-version.sh --at`, and SHALL fail when that version's major is 2 or more and the module path in
`go.mod` does not end in `/v<major>`, or when the path ends in a major that the version does not have. A commit that
releases nothing SHALL pass. The check reads `master` and the version tags of `origin`; where it cannot, it SHALL fail
and say that it could not run.

#### Scenario: A breaking change on a module of the major before
- **WHEN** the next version is `v2.0.0` and the module path has no `/v2`
- **THEN** `make quick` fails, naming the version and the path it needs

#### Scenario: The path carries the major
- **WHEN** the next version is `v2.0.1` and the module path ends in `/v2`
- **THEN** the check passes

## ADDED Requirements

### Requirement: `secrets retire` needs no key

`machinator secrets retire [--discard]` SHALL need the database alone, and neither `--secrets-key` nor
`--secrets-key-file`, so that a database restored without its key can be brought up. It SHALL act on the whole hub, as
`secrets rotate` does. What it does is in the `security` spec. After `--discard` it SHALL print the settings to remove
before the hub is started.

#### Scenario: A restored database whose key is lost
- **WHEN** `machinator secrets retire --discard` runs with no key setting and no user has a second factor on
- **THEN** it succeeds

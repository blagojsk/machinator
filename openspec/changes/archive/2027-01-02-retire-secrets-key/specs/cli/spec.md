## ADDED Requirements

### Requirement: `secrets retire` needs no key

`machinator secrets retire [--discard]` SHALL need the database alone, and neither `--secrets-key` nor
`--secrets-key-file`, so that a database restored without its key can be brought up. It SHALL act on the whole hub, as
`secrets rotate` does. What it does is in the `security` spec. With and without `--discard` it SHALL end with the
settings to take out before the hub is started: `MACHINATOR_SECRETS_KEY`, `MACHINATOR_SECRETS_KEY_FILE`,
`MACHINATOR_SECRETS_KEY_NEXT_FILE`, `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` and `MACHINATOR_HUB_REQUIRE_TWO_FACTOR`.

#### Scenario: A restored database whose key is lost
- **WHEN** `machinator secrets retire --discard` runs with no key setting and no user has a second factor on
- **THEN** it succeeds

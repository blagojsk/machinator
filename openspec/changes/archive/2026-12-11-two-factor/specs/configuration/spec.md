## ADDED Requirements

### Requirement: A hub variable requires a second factor of every person

The hub SHALL read this variable, with the flag of the same meaning:

| Variable | Flag | Default | Meaning |
|---|---|---|---|
| `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` | `--require-two-factor` | off | `1` requires every person who signs in to the dashboard, the platform operator included, to have a second factor; see the `organizations` spec. API tokens, host tokens and the MCP endpoint are not affected |

The variable SHALL turn it on with `1`; unset, empty and `0` leave it off, and any other value (`true`, `yes`, ` 1`)
SHALL make the hub refuse to start with an error that names the variable and the accepted values, so a requirement an
operator meant to set cannot silently stay off.

The hub SHALL refuse to start in either of these cases, naming the variable:

| Case | Message |
|---|---|
| the requirement is on and `MACHINATOR_SECRETS_KEY` is unset | `hub: refusing to start: --require-two-factor needs MACHINATOR_SECRETS_KEY` |
| a `users` row holds a `totp_secret_ciphertext` and `MACHINATOR_SECRETS_KEY` is unset | `hub: refusing to start: the database holds a second factor and MACHINATOR_SECRETS_KEY is unset` |

A hub with the requirement off, no stored second factor and no key SHALL start normally.

#### Scenario: Only `1` turns the requirement on
- **WHEN** the hub starts with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR=0` or with it empty
- **THEN** the requirement is off

#### Scenario: Any other value is refused
- **WHEN** the hub starts with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR=true`
- **THEN** it exits with `hub: refusing to start`, naming `MACHINATOR_HUB_REQUIRE_TWO_FACTOR`
  and that `1`, `0` or empty are accepted

#### Scenario: The flag wins over the variable
- **WHEN** the hub starts with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR=1` and `--require-two-factor=false`
- **THEN** the requirement is off

#### Scenario: The requirement without a key
- **WHEN** the hub starts with `--require-two-factor` and no `MACHINATOR_SECRETS_KEY`
- **THEN** it exits with `hub: refusing to start: --require-two-factor needs MACHINATOR_SECRETS_KEY`

#### Scenario: A stored second factor without a key
- **WHEN** a user has enrolled and the hub starts with no `MACHINATOR_SECRETS_KEY`
- **THEN** it exits with
  `hub: refusing to start: the database holds a second factor and MACHINATOR_SECRETS_KEY is unset`

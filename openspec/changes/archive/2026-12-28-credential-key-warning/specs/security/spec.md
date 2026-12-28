## MODIFIED Requirements

### Requirement: The secrets key is read from a file

`machinator hub` and every management command that takes `--secrets-key` SHALL also take `--secrets-key-file`
(`MACHINATOR_SECRETS_KEY_FILE`): the path of a file whose content, with leading and trailing white space removed,
is standard base64 of exactly 32 bytes. The file SHALL be read once, when the command starts. A file that cannot
be read, is not base64 or does not decode to 32 bytes SHALL stop the command with
`secrets key file <path>: <reason>`, which the hub prefixes with `hub: refusing to start: `; the message SHALL
name the path and never any part of the content. A file readable or writable by its group or by others SHALL be
logged at `warn` as `secrets key file <path> is readable by others` and SHALL still be used, because a container
secret arrives with a mode the hub does not choose. A systemd credential SHALL NOT be logged so: a regular file, not a
link, of mode exactly 0440, directly in the absolute path that `CREDENTIALS_DIRECTORY` names. systemd lets the service's
user in through an access list there, so the group bit lets no group in.

`--secrets-key` (`MACHINATOR_SECRETS_KEY`) SHALL keep working on a hub in direct mode (next requirement). The hub
SHALL log at `warn`, at every start where it is set,
`MACHINATOR_SECRETS_KEY is set in the environment; move the key to a file (MACHINATOR_SECRETS_KEY_FILE)`.
No log line, event, error or command output SHALL carry a key, a wrapped key or any part of either.

#### Scenario: The hub starts with a key file

- **WHEN** the hub starts with `MACHINATOR_SECRETS_KEY_FILE` naming a file that holds base64 of 32 bytes and
  `MACHINATOR_SECRETS_KEY` unset
- **THEN** it starts, seals and opens values, and reads no key from its environment

#### Scenario: A key file that is not a key

- **WHEN** the hub starts with `MACHINATOR_SECRETS_KEY_FILE` naming a file that holds 16 bytes of base64
- **THEN** it exits with `hub: refusing to start: secrets key file <path>: ` followed by the reason
- **AND** the message contains no part of the file's content

#### Scenario: The key file is a systemd credential

- **WHEN** the hub runs under systemd with `LoadCredential=` and `MACHINATOR_SECRETS_KEY_FILE` naming that credential
- **THEN** it logs no warning about who can read the file

#### Scenario: The environment variable is still set

- **WHEN** the hub starts with `MACHINATOR_SECRETS_KEY` set
- **THEN** it logs the warning that names `MACHINATOR_SECRETS_KEY_FILE`

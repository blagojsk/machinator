## MODIFIED Requirements

### Requirement: Variable and secrets management

`var set|list|unset|import`, `secrets rotate` and `secrets status` SHALL manage variables and the key they are
sealed under. `var list` SHALL show a secret as `<secret>`, like everything else that reads one. The variable
commands, `app hook`, `source add` and `registry add` SHALL need a secrets key: `--secrets-key`
(`MACHINATOR_SECRETS_KEY`) or `--secrets-key-file` (`MACHINATOR_SECRETS_KEY_FILE`), and against a hub in wrapped
mode the file (`security` spec). `source list`, `show` and `remove`, `registry list` and `remove` and `secrets
status` SHALL NOT need one, because none of them opens a ciphertext.

`secrets rotate --new-key <base64>` SHALL rotate a hub in direct mode and `secrets rotate` alone a hub in wrapped
mode, each refused in the other mode with the text the `variables` spec gives. `secrets status` SHALL print what
the `security` spec says and no key.

#### Scenario: `var list` never shows a secret's value
- **WHEN** `machinator var list` is run and one of the variables is a secret
- **THEN** that variable's value is shown as `<secret>`

#### Scenario: Commands that open no ciphertext need no secrets key
- **WHEN** `machinator source list`, `source show`, `source remove`, `registry list`, `registry remove` or
  `secrets status` is run
- **THEN** the command succeeds with no `--secrets-key`, `--secrets-key-file` or their variables given

#### Scenario: A variable is set with the key in a file
- **WHEN** `machinator var set NAME=value --secrets-key-file <path>` is run with `MACHINATOR_SECRETS_KEY` unset
- **THEN** the variable is stored sealed and `var list` shows it

#### Scenario: A variable command on a wrapped hub without the file
- **WHEN** `machinator var set NAME=value --secrets-key <base64>` is run against a hub in wrapped mode
- **THEN** it exits non-zero with `this hub keeps its data keys in the database; it needs --secrets-key-file
  (MACHINATOR_SECRETS_KEY_FILE)`

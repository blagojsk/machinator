## ADDED Requirements

### Requirement: Help text shows no value from the environment

A command's usage text SHALL NOT show the value of a text flag that was taken from the environment, whether the usage
was asked for with `-h` or follows a mistake in how the command was typed. It SHALL still name the variable, and
while the variable is unset SHALL show the flag's built-in default.

#### Scenario: Help on a host whose environment holds the database address
- **WHEN** `machinator host add -h` runs with `MACHINATOR_DATABASE_URL` set to an address with a password
- **THEN** the text names `MACHINATOR_DATABASE_URL` and shows neither the address nor the password

#### Scenario: A wrong flag
- **WHEN** a command is given a flag it does not have while a token is in the environment
- **THEN** the usage that follows the error does not show the token

#### Scenario: A built-in default
- **WHEN** `machinator hub -h` runs with no variable set
- **THEN** it shows the default listen address

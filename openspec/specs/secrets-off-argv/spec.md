# secrets-off-argv Specification

## Purpose
Secrets off the command line keeps a secret out of every argument machinator builds, on the hub's and the agent's
side alike, and in the installer: it reaches the tool that needs it through a configuration file or standard input,
where `ps` and `/proc/<pid>/cmdline` do not show it. This capability defines the rule and how each tool is handed its
secret.

## Requirements

### Requirement: No command line machinator builds carries a secret

No command line the hub, the agent, the `hub backup` commands or `deploy/install.sh` build SHALL hold a secret as an
argument or as part of one. A secret here is a host's token, the hub's GitHub token, the hub backup's passphrase and
the secret access key of its bucket. A secret SHALL reach a tool through the environment, a configuration file or
standard input:

| Tool | Secret | How it arrives |
|---|---|---|
| `curl` and `wget` run by `deploy/install.sh` | the GitHub token | `curl -K -` on standard input; `wget --config` naming a file of mode 0600 |

No other command machinator builds is given a secret: the collectors' `systemctl`, `journalctl` and `apt-check` need
none, and the hub backup's `pg_dump` and `pg_restore` run as a role that needs no password (`hub-backup` spec).
`deploy/install.sh` SHALL refuse a GitHub token when the only downloader is a `wget` that cannot read a
configuration file.

The rule SHALL NOT extend to a command line a person types (`install.sh agent --token`, `machinator …
--token`), each of which has a variable or `-` beside the flag.

#### Scenario: The installer's downloads keep the GitHub token off their command lines
- **WHEN** `deploy/install.sh` installs from a private repository with a GitHub token
- **THEN** no `curl` or `wget` it runs has the token among its arguments

#### Scenario: A new command builder is covered without being remembered
- **WHEN** a function that builds a command is added and the test that lists the builders is not told
- **THEN** that test fails and names the function

## MODIFIED Requirements

### Requirement: The units that run the backup and the drill time out, alert and are never enabled for the operator

`deploy/hub-backup/` SHALL hold `machinator-hub-backup.service` and `.timer`,
`machinator-hub-restore-drill.service` and `.timer`, and `hub-backup.env.example`. Each service SHALL be
`Type=oneshot`, SHALL read `EnvironmentFile=/etc/machinator/hub-backup.env`, SHALL set `TimeoutStartSec=1h`,
and SHALL name `OnFailure=machinator-alert@%N.service`, `deploy/hub-backup/machinator-alert@.service`. The backup's
`ExecStart` SHALL be `/usr/local/bin/machinator hub backup` and the drill's `/usr/local/bin/machinator hub
restore-drill`. The backup's timer SHALL be `OnCalendar=*-*-* 03:30:00`, the drill's `OnCalendar=*-*-01 05:00:00`, both
in the host's own time zone with `RandomizedDelaySec=5m` and `Persistent=true`.

`deploy/install.sh hub --with-backup` SHALL write those four units and the alert unit to `/etc/systemd/system`,
SHALL write `/etc/machinator/hub-backup.env` (mode `0600`) from the example with
`MACHINATOR_HUB_BACKUP_SOURCE=compose`, `MACHINATOR_HUB_BACKUP_COMPOSE_FILE` naming the install's own `compose.yml`
and `MACHINATOR_HUB_BACKUP_FILES` naming its own `.env`, both under the directory `--dir` gives. Those three values
SHALL be put in place of the example's own lines for those settings, so every setting appears in the file exactly
once. With `--with-backup`, `--dir` SHALL pass the installer's own `require_abs_dir`, the check `--bin-dir` and
`--config-dir` already pass, before anything is installed: a value that is not an absolute path is refused with
`--dir must be an absolute path`, one holding whitespace, a quote, a backslash or `$` with `--dir must not hold
whitespace, a quote, a backslash or $`, and one holding `|` or `&` with `--dir must not hold | or &`. The checks
apply in the order `require_abs_dir` makes them, the unsafe characters first, then the absolute path, then `|` and
`&`, and the comma after all three, so a relative value that also holds a space, such as `a b`, is refused with
`--dir must not hold whitespace, a quote, a backslash or $` and not with the absolute-path message. A value holding
a comma SHALL be refused with `--dir must not hold a comma`, because `MACHINATOR_HUB_BACKUP_FILES` is split on
commas. The backup commands refuse a relative compose file and a relative file, and the other characters would
change what the substitution writes or what systemd reads back. It SHALL generate `/etc/machinator/hub-backup.key`
(mode `0600`). It SHALL keep an environment file and a key file that already exist, SHALL never print the
passphrase, SHALL say that the key file must be copied off the host, and SHALL enable neither timer: it prints the
two `systemctl enable --now` commands for the operator. Without `--with-backup` the installer SHALL write none of
this.

#### Scenario: A unit without its timeout fails the gate

- **WHEN** `TimeoutStartSec=` is removed from `machinator-hub-backup.service`
- **THEN** `deploy/hub-backup/test-units` exits non-zero naming the unit

#### Scenario: A timer that would not catch up fails the gate

- **WHEN** `Persistent=true` is removed from `machinator-hub-backup.timer`, or sits outside `[Timer]`
- **THEN** `deploy/hub-backup/test-units` exits non-zero naming the timer

#### Scenario: The installer enables nothing

- **WHEN** `deploy/install.sh hub --with-backup` finishes on a new host
- **THEN** both timers are installed and neither is enabled
- **AND** the output names `/etc/machinator/hub-backup.key` and does not contain its content

#### Scenario: An install in another directory backs up that directory's stack

- **WHEN** `deploy/install.sh hub --dir /srv/m --with-backup` finishes
- **THEN** `/etc/machinator/hub-backup.env` holds `MACHINATOR_HUB_BACKUP_COMPOSE_FILE=/srv/m/compose.yml` and
  `MACHINATOR_HUB_BACKUP_FILES=/srv/m/.env`

#### Scenario: Every setting is in the environment file once

- **WHEN** `deploy/install.sh hub --with-backup` has written `/etc/machinator/hub-backup.env`
- **THEN** no variable name starts more than one line of it

#### Scenario: A relative directory is refused with the backup

- **WHEN** `deploy/install.sh hub --dir m --with-backup` runs
- **THEN** it exits non-zero with `--dir must be an absolute path` and writes no unit, environment file or key
  file

#### Scenario: A directory holding a comma is refused with the backup

- **WHEN** `deploy/install.sh hub --dir /srv/a,b --with-backup` runs
- **THEN** it exits non-zero with `--dir must not hold a comma` and writes no unit, environment file or key
  file

#### Scenario: A second run keeps the passphrase

- **WHEN** `deploy/install.sh hub --with-backup` runs on a host that already has
  `/etc/machinator/hub-backup.key`
- **THEN** the file is unchanged

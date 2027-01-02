## Empty, not NULL and not deleted

Seven of the nine organization columns are `NOT NULL`, and a check on `engine_targets` wants a URL on a PostgreSQL
target that names no database. Deleting the rows would change what the hub answers: `databases` decides what a
restricted token reaches, `git_sources` and `registries` are named by applications that are still listed, and a
deleted tunnel credential takes its host's tunnel with it. So every row stays.

A value becomes zero bytes long in all nine, which every constraint allows. A sealed value is never shorter than 28
bytes, so the two cannot be taken for each other. What counts, probes or rotates sealed values looks for
`octet_length(column) > 0`.

Not chosen: a migration that drops the constraints, for a state the next release's drop of the tables ends anyway; and a
setting that starts a hub despite sealed values, which would leave them in every backup.

## One transaction, which counts what it did

The command takes the rotation's lock without waiting, and refuses when it is held. In one transaction that reaches
every organization, it locks the users, refuses if one has a second factor on, empties the nine columns, clears second
factors that were never confirmed, and deletes the recovery codes and every row of `secrets_keys`. It writes an
`action` event in every organization whenever it changed anything, also where only data keys went. Before the commit
it compares the rows changed with the rows counted, and counts again: anything but zero rolls it all back.

Row-level security could make both counts zero by hiding the rows. So every table of the inventory is tested to have a
policy that lets the hub's own pass through, and the command is tested under a role that the policies bind.

An unconfirmed second factor is cleared and not refused: it protects nobody, and it lasts until its user tries again.

## A hub that still runs

The command cannot see one, and the hub holds its keys in memory. In wrapped mode, confirming a second factor and
beginning one therefore also ask for an active data key in the database, under a lock on the user's row: a retirement
locks every user, so either it counts what was begun or the user is refused. In direct mode a second factor confirmed in
between is sealed under a key that is going away: the next start without a key refuses and says so, and `user
reset-two-factor` repairs it. The README has the hub stopped first. A lock that every hub holds for its lifetime would
show it, at the price of a connection for each, and not for an older release.

## The order on a host

Back up; stop the hub; `secrets retire`, then with `--discard`; change the configuration; start the hub. The settings to
take out are the five that the command names: three hold or name a key, and the hub refuses to start without one while
`MACHINATOR_HUB_SECRETS_ROTATE_EVERY` or `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` is on. A key file that stays configured is
adopted again at the next start.

The rest depends on where the key is:

- In a file of its own: take it out of `MACHINATOR_HUB_BACKUP_FILES`, or every backup fails once it is gone, and remove
  the file last.
- In the `.env` of a Compose install: empty the line or delete it, and change nothing else. The file holds the database
  passwords, so it stays, and stays in the backup.

A copy of the key is kept for as long as a backup made under it.

## Status

Answered 2026-12-15 by the owner in chat, "Approve all", to the batch's list of recommendations: decisions 2 to 9
take their recommendation. Decision 1, migration `039`, was approved the same day in chat, "Yes, all four", to
migrations 036 to 039; decision 10 is unanswered.

Planned on 2026-12-14: `design.md` and `tasks.md` are written and nothing is built. It waits on the owner for the
decisions below: decision 1 (a migration) needs an explicit yes before task 2.1.

Planning found one defect in what is already shipped, which this change fixes first (decision 6): `secrets rotate`
re-encrypts five of the nine sealed columns that hang off an organization. A run today leaves every managed
database password, storage target secret, engine target URL and deploy hook secret under the old key, with no
copy of that key left. **Until task 1.1 ships, `secrets rotate` must not be run on any hub that holds one.**

## Decisions for the owner

1. **A migration.** One table, `secrets_keys`, `039_secrets_keys.sql`, the last of the batch's fixed order
   (`more-databases` `036`,
   `provisioned-servers-in-projects` `037`, `preview-deployments` `038`), so that its new schema test classifies
   every `BYTEA` column the others add. It holds the hub's data
   keys, each wrapped under the key the owner places. It is what lets the hub rotate without anyone writing a file
   on the host. Recommendation: yes. Without it the fallback is `design.md`, "Rejected: two key files and no
   table": the hub re-encrypts online, but every rotation still needs the owner to place a key on the host first.
   No change to `go.mod`.
2. **The environment variable stays, for a hub that has not moved.** `MACHINATOR_SECRETS_KEY` keeps working exactly
   as today on a hub with no row in `secrets_keys`: Docker Compose installs, a development hub, and the previous
   release during a rollback. The hub warns at every start it is set. A hub that has moved to a key file never
   reads its key from the environment again, and refuses to rotate while the variable is still set. The
   alternative is to refuse the variable outright, which stops every existing install at its next upgrade until
   someone moves the key by hand, and leaves the previous binary nothing to start with when a release is put
   back by hand. Recommendation: keep it as described; a hub moves to the file when its operator places one.
3. **Where the key lives.** A root-only file, such as `/etc/machinator/secrets.key`, `root:root` mode 0600,
   handed to the unit by systemd's `LoadCredential=` in a drop-in, so the hub reads it from its credentials
   directory and it is in no environment, no env file and no `systemctl show`. Rejected: a KMS (a new dependency or
   a hand-written signing client, and its credential would sit on the same host); `LoadCredentialEncrypted=` (the
   host key that opens it lives on the same disk, so it guards only a copied `/etc`; it can be added later without a
   hub change). Recommendation: the plain credential file.
4. **A new key, not the old value moved.** The value in `hub.env` today has been readable by everything that reads
   that file. Recommendation: the owner generates a new 32-byte key, keeps a copy off the host, and places it; the
   hub adopts the old value as its first data key and the first rotation retires it. Nothing of it stays in the
   database after that: the key recovery codes are hashed under (decision 7) is a one-way derivation of it, not a
   copy.
5. **Scheduled rotation ships off.** `MACHINATOR_HUB_SECRETS_ROTATE_EVERY` is unset by default. The first rotation
   is the point after which the previous release can no longer open the hub's secrets, so it should be a
   deliberate step: one `machinator secrets rotate`, then the schedule. Recommendation: off
   by default, `2160h` (90 days) once the manual rotation has retired its previous key.
6. **The rotation defect is fixed here, not as a hotfix alone.** `.claude/rules/gates.md` lets a security fix ship
   alone from master. The defect loses data only when someone runs `secrets rotate`, nobody runs it on a
   schedule. Recommendation: fix it as this line's first task and do not
   run `secrets rotate` until it ships. Say if it should ship alone instead.
7. **Recovery codes survive a hub-run rotation.** Today every rotation deletes every person's recovery codes,
   because a keyed hash cannot be moved. On a schedule that would empty them every period. Recommendation: the
   hash key becomes its own key in `secrets_keys`, which a data-key rotation does not touch, so codes are kept;
   the operator-run `secrets rotate --new-key` on a hub still in direct mode deletes them as it does today.
8. **Docker Compose and `deploy/install.sh` are left as they are.** A Compose install keeps the key in its `.env`
   (direct mode) and gains no hub-run rotation until its operator mounts a key file by hand; the README says how.
   Moving the installer to a Compose secret touches `install.sh`, whose test needs an OrbStack machine and is
   not in `make check`. Recommendation: a follow-up change, not this one.

9. **The key file in a backup.** An app's env file is normally backed up with its database, because "a restore
   needs it"; once the key has moved to a file, it is no longer in that file. Either the key file is added to what
   the host's backup takes, or the owner's copy off the host is the only one. `hub-backup` covers self-hosted hubs:
   its decision 4 lets an operator list their own key file in `MACHINATOR_HUB_BACKUP_FILES`. Recommendation: that,
   and the owner's copy off the host; 10.1 says so.
10. **A question, not a choice: has `secrets rotate` ever been run on an existing hub?** If it has, that hub holds
    rows under two keys already. The move to a key file tries a row of every sealed column and refuses, naming
    the table, when one does not open, so it would be found, but the owner knowing beforehand saves a failed
    start.

## Why

**What.** IP allowlists for the dashboard and the API, token expiry and rotation, and audit log export are
already built — see the `organizations`, `store` and `api` specs. Secrets encrypted at rest are already built
too — see the `variables` spec. What is left here is the key itself living somewhere better than an
environment variable, and a rotation the hub runs rather than an operator.

**What exists.** `MACHINATOR_SECRETS_KEY` is base64 of 32 bytes read from the hub's environment (on a systemd install,
from `/etc/machinator/hub.env`). Every sealed value is AES-256-GCM under
a key derived from it per organization or per user (`internal/hub/store/secrets.go`, `twofactor.go`).
`machinator secrets rotate --new-key` re-encrypts under a key the operator supplies and then needs the operator
to change the environment and restart the hub; while it runs, a running hub cannot open the rows already
re-encrypted and can have a value it writes overwritten with the older one, and it deletes every recovery
code.

**Why this shape.** The hub cannot write a root-only file, and no agent may place a key on a host. So the key the
owner places becomes a key-encryption key that changes rarely, and the keys that seal data are generated by the
hub and kept in the database wrapped under it. The hub can then rotate the data key on a schedule with no host
step, a crash midway resumes from the database, and replacing the owner's key is one small transaction.

## What Changes

- Adds `--secrets-key-file` (`MACHINATOR_SECRETS_KEY_FILE`) to `machinator hub` and to every management command
  that takes `--secrets-key`, and `--secrets-key-next-file` (`MACHINATOR_SECRETS_KEY_NEXT_FILE`) and
  `--secrets-rotate-every` (`MACHINATOR_HUB_SECRETS_ROTATE_EVERY`) to `machinator hub` alone. While a key file is
  being replaced a management command is given the first file as its `--secrets-key-file` until the hub has
  been restarted with the next file, and the next file from that restart until it is promoted.
- Adds a migration: the table `secrets_keys`, above tenancy (decision 1).
- Adds hub-run rotation of the data key: on a schedule, or started with `machinator secrets rotate` (no
  `--new-key`); resumable, with the previous key readable until a 24-hour drain has passed.
- Adds `machinator secrets status`.
- Fixes `secrets rotate` and the hub's start-up refusal to cover all ten sealed columns, with a schema test that
  fails on a `BYTEA` column no one has classified.
- Adds no route, no tool, no command kind and no dependency. The tool count does not change.

## Capabilities

### New Capabilities

- `security`: where the secrets key is read from, the wrapped data keys, the rotation the hub runs itself, and
  replacing the key file.

### Modified Capabilities

- `variables`: key rotation covers every sealed column and names the two modes; the start-up refusal counts every
  sealed column and either key source.
- `store`: the TOTP secret and the recovery code hash name the key they are derived from in each mode.
- `cli`: `secrets status`, `secrets rotate` without `--new-key`, and `--secrets-key-file`.

The `configuration` table's new rows and the one clause of `organizations` that names `MACHINATOR_SECRETS_KEY` are
edited by hand at archive (`tasks.md` 12.1), as `project-access` did with the tables other lines add to. `api` and
`mcp` are not touched: nothing here is reachable over either.

## Prerequisites

The owner's yes to decision 1 before the migration is written.

## Impact

Builds on `variables`, `store`, `cli`, `configuration` and `organizations`. Code: `internal/hub/store`
(key ring, rotation, one migration), `internal/hub` (the rotation tick), `internal/cli` (flags, `secrets`), `deploy/`
(`hub.env.example`, the unit's comment), `Makefile`, `README.md`.

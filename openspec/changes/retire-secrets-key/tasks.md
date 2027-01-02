## 1. Store

- [ ] 1.1 The count, the probe and the rotations look for a value longer than zero bytes. Verified by a test that seeds
      emptied values and starts, adopts a key file and rotates.
- [ ] 1.2 The report and the retirement, in `internal/hub/store/retire.go`. Verified by tests over an earlier release's
      rows in two organizations: the counts, what stays, each refusal, a second run, and a failure before the commit.
- [ ] 1.3 The same under a role that row-level security binds, and a schema test that every table of the inventory
      lets the hub's own pass through.

## 2. Hub and commands

- [ ] 2.1 `secrets retire`, its help and its output. Verified by tests through `Run`, among them a hub that starts
      without a key afterwards, and no key or value in the output.
- [ ] 2.2 A hub in wrapped mode drops its keys when it finds no row. Verified by a test of the reload and of the
      refusal.

## 3. Installer and README

- [ ] 3.1 `install.sh hub` keeps an empty key line of an existing `.env`. Verified by the installer's test, which also
      shows that a new install gets a key.
- [ ] 3.2 The README has the order on a host, what is lost, and what a release before this one needs.

## 4. Record

- [ ] 4.1 Tried by hand on a scratch hub, in both modes. `make check`, and the change archived.

## 1. Store

- [x] 1.1 The count, the probe and the rotations look for a value longer than zero bytes. Verified by a test that seeds
      emptied values and starts, adopts a key file and rotates.
- [x] 1.2 The report and the retirement, in `internal/hub/store/retire.go`. Verified by tests over an earlier
      release's rows in two organizations: the counts, what stays, each refusal, data keys alone, a second run, and a
      failure before the commit.
- [x] 1.3 The same under a role that row-level security binds, and a schema test that every table of the inventory
      lets the hub's own pass through.

## 2. Hub and commands

- [x] 2.1 `secrets retire`, its help and its output. Verified by tests through `Run`, among them a hub that starts
      without a key afterwards, and no key or value in the output.
- [x] 2.2 Confirming a second factor asks for an active data key. Verified by a test that retires the key under an open
      store.

## 3. Installer and README

- [x] 3.1 `install.sh hub` makes a key only where there is no `.env`. Verified by the installer's test: a new install,
      an empty line, and no line.
- [x] 3.2 The README has the order on a host for both places of the key, what is lost, and what an earlier release
      needs. Verified by following it on a scratch hub in each mode.

## 4. Record

- [x] 4.1 `make check`, and the change archived.

## 1. Repository

- [x] 1.1 The two service units and the two units `deploy/install.sh` writes name `machinator-alert@%N.service`.
      Verified by `git grep -n 'OnFailure=.*%n' -- 'deploy/**/*.service' deploy/install.sh` finding nothing and by
      `deploy/install_backup_test.sh` in `make quick`.
- [x] 1.2 `deploy/hub-backup/test-units` requires the `%N` line and rejects `%n`.
      Verified by it failing on a copy of master's units (one FAIL line per unit, naming `%n`) and passing after.
- [x] 1.3 `test-units-broken` rejects a copy that holds a `%N` line and a second `%n` line.
      Verified by it failing with the `%n` guard removed and passing with it.

## 2. Archive

- [x] 2.1 Archive this change. Verified by `make specs-check`.

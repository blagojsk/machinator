## 1. Fix

- [x] 1.1 `deploy/install.sh`: `write_hub_env` writes the image's tag. Verified in `deploy/install_backup_test.sh`,
      which also fails if the release stops tagging images that way.
- [x] 1.2 `internal/cli/hubupdate.go`: the commands printed inside a container name the image's tag. Verified in
      `internal/cli/hubupdate_test.go`.
- [x] 1.3 `deploy/install.sh`: a failed look at the hub's `/version` is tried again. Verified in
      `deploy/install_fetch_test.sh`, with a stub that fails twice as a starting hub does.
- [x] 1.4 On a fresh machine: `install.sh hub --with-backup` from v0.34.2 with this change, over the install that had
      failed, then a backup, the restore drill and a restore into an empty database.

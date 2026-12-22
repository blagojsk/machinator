## 1. A role of the hub's own

- [x] 1.1 Add `db-role` to `deploy/compose.yml` and its copy in `install.sh`. Verified by `make install-check` and
      `deploy/compose_role_test.sh`.
- [x] 1.2 Generate and keep `POSTGRES_HUB_PASSWORD` in `install.sh`, and set it in `make compose-local`. Verified by
      `deploy/install_backup_test.sh`.
- [x] 1.3 Test the empty volume, the old volume, a second `up` and a restore in `deploy/compose_role_test.sh`, run by
      `make heavy`.
- [x] 1.4 Describe the role and the restore's last step in the README.

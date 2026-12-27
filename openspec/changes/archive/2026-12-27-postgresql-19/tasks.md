## 1. PostgreSQL 19

- [x] 1.1 The tests' server, in the `Makefile`, `storetest` and `internal/hubbackup`. Verified by `make test-all`.
- [x] 1.2 `deploy/compose.yml`, its copy in `deploy/install.sh` and the example files. Verified by `make install-check`
      and `deploy/compose_role_test.sh` on an empty volume.
- [x] 1.3 `internal/model/databases.go`: the default image. Verified in `internal/model/databases_test.go`,
      `internal/hub` against the golden compose files, and `internal/e2e`.
- [x] 1.4 `deploy/install.sh`: `move_postgres`. Verified in `deploy/compose_role_test.sh`, on a volume PostgreSQL 18
      wrote: a second install at once, a volume in use, a hangup during the dump, a failure after the swap, the move
      with a hangup in the swap, and a second run that changes nothing.

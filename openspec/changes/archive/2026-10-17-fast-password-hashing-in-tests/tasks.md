## 1. Store

- [x] 1.1 `productionPasswordIterations` (600 000) and `testPasswordIterations` (1 000) as constants,
  `passwordIterations` as the variable new hashes read; `UseTestPasswordCost` panics outside a test binary;
  verified by `TestPasswordCost`
- [x] 1.2 `decoyHash` carries the current count; verified by `TestPasswordCost`
- [x] 1.3 `storetest.Main` calls `store.UseTestPasswordCost`; verified by `TestPasswordCost` failing when it does not
- [x] 1.4 `internal/hub/web` under `-race`, alone: 472.6 s on master, 39.7 s on the branch

## 2. Ritual

- [x] 2.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
  `openspec validate --all --strict --no-interactive`

## 1. The check

- [x] 1.1 `check-module-path.sh` and its test, in `make quick`. Verified by the test's eight cases, and by its failure
      on master as it is: `v2.0.0 needs a module path that ends in /v2`.

## 2. The path

- [ ] 2.1 `go.mod` and every import carry `/v2`, and the documents that name the import path.
- [ ] 2.2 A build of a clean checkout that is tagged v2.0.1 in a scratch clone passes `check-build-info.sh`.

## 3. Record

- [ ] 3.1 `make check`, and the change archived.

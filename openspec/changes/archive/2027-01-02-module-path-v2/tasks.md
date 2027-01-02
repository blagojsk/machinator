## 1. The check

- [x] 1.1 `check-module-path.sh` and its test, in `make quick`. Verified by the test's eight cases, and by its failure
      on master as it is: `v2.0.0 needs a module path that ends in /v2`.

## 2. The path

- [x] 2.1 `go.mod` and every import carry `/v2`. Verified by the build, `go mod tidy -diff` and a search for the old path:
      no document names it as an import.
- [x] 2.2 A scratch clone tagged v2.0.1 builds the whole release. Verified by `goreleaser release --skip=publish` there:
      its three archives passed `check-build-info.sh`, and the binary answers 2.0.1.

## 3. Record

- [x] 3.1 The change is archived. Verified by the whole gate recorded on its pull request, without which it does not
      merge.

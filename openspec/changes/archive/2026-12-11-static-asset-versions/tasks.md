## 1. Versioned URLs

- [x] 1.1 `internal/hub/web`: hash every embedded static file once at start; a `static` template function returns
      `/static/<name>?v=<12 hex>` and fails template execution for a name the embed does not hold; every
      `/static/` reference in the templates uses it. Verified by a table test: each template-rendered page's
      `/static/` URLs carry the hash of the file they name, and an unknown name fails.
- [x] 1.2 The static handler: `v` equal to the file's hash → `public, max-age=31536000, immutable`; absent or
      different → `no-cache`. Verified by a table test over the three cases with `httptest`.
- [x] 1.3 Browser drive on a scratch hub: the page's CSS and scripts load with `?v=`, and a changed `app.css`
      (rebuilt binary) gets a new URL. Verified by reading the served HTML before and after.

## 2. Spec

- [x] 2.1 The `dashboard` spec gains the requirement. Verified by `openspec validate --all --strict`.

## 3. Ritual

- [x] 3.1 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...`, `make install-check`,
      `openspec validate --all --strict --no-interactive`; no tool was added, so no recount.

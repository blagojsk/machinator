## 1. The files

- [x] 1.1 Add `site/` and `wrangler.jsonc`. Verified with `wrangler dev`: `/` answers 200, `/index.html` a 302 to `/`,
      an unknown path and every file outside `site/` a 404, with the headers on each; the five files a visitor gets are
      byte for byte the live site's; in a browser the fonts load and the console is empty.
- [x] 1.2 Add `.github/scripts/check-site.sh` and `make site-check`. Verified by `test-check-site.sh`, which breaks a
      copy of the website one way at a time and expects each to be refused.
- [x] 1.3 Say in `README.md` where the website is and how a change to it is committed. Verified with
      `standards/scripts/next-version.sh --at HEAD` on this branch, which finds nothing to release.

## 2. The ritual

- [x] 2.1 `openspec validate --all --strict --no-interactive` and `make quick`. Verified by their exit codes.
- [x] 2.2 `gofmt -l .`, `go vet ./...`, `go test -race -count=1 ./...` and `make install-check`, in `make check`.
      Verified by the gate recorded on the pull request.

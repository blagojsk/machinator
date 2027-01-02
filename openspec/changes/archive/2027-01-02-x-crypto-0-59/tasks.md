## 1. The update

- [x] 1.1 `go.mod` and `go.sum`. Verified by `make check` and `go mod tidy -diff`.
- [x] 1.2 A DSA key file is refused. Verified in `internal/hub/sshmode/conn_test.go`, which fails on 0.57.0.
- [x] 1.3 SSH mode against an OpenSSH server: a report, a changed host key refused, and the new one trusted. Verified
      by hand with a local hub.
- [x] 1.4 `deploy/link_tools.sh`, for the installer's two tests that run with a PATH of their own. Verified by both
      tests, on a host where `rm` is a script too.

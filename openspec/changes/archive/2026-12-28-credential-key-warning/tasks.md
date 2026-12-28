## 1. Fix

- [x] 1.1 `internal/cli/secretskey.go`: a systemd credential is not warned about. Verified in
      `internal/cli/secretskey_test.go`: no warning for a credential of mode 0440, and one for the modes 0444, 0640 and
      0460, for a link, a relative directory, no credentials directory, another one, and a directory below it.
- [x] 1.2 Under systemd 255 on Ubuntu 24.04, a command run as a service with `LoadCredential=` warned before this change
      and does not after it.

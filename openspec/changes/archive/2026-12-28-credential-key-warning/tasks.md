## 1. Fix

- [x] 1.1 `internal/cli/secretskey.go`: the group bits of a systemd credential are not counted. Verified in
      `internal/cli/secretskey_test.go`: no warning for a credential of mode 0440, and one for mode 0444, for the same
      file with no credentials directory, with another one, and in a directory below it.
- [x] 1.2 Under systemd 255 on Ubuntu 24.04, a command run as a service with `LoadCredential=` warned before this change
      and does not after it.

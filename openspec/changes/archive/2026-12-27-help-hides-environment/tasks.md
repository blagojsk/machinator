## 1. Fix

- [x] 1.1 `internal/cli/cli.go`: the usage text hides a text default that came from the environment. Verified in
      `internal/cli/helpsecrets_test.go`, which finds every command and every variable in the source, sets the variables
      to a marker and looks for it in each command's help. It fails without the fix.
- [x] 1.2 Built-in defaults still show. Verified in the same file.

## Status

Built 2027-01-02.

## Why

`golang.org/x/crypto` 0.57.0 has a published advisory, GO-2026-5932. It is about `openpgp`, which machinator does not
use. SSH mode and the relay tunnel do use the library's `ssh` package, so it is kept on a current version.

## What Changes

- `golang.org/x/crypto` goes from 0.57.0 to 0.59.0, with the `golang.org/x` modules it needs.
- **BREAKING** That version no longer knows DSA (`ssh-dss`) keys. An SSH host is not reached with a DSA key file, nor
  when a DSA key is the only host key it has.
- The dependency table names the versions in `go.mod`, which two other rows no longer did.
- The installer's tests also pass where a program they link, such as `rm`, is a wrapper script.

## Capabilities

### Modified Capabilities

- `architecture`: the dependency table, and the refusal of DSA keys.

## Impact

OpenSSH has not accepted DSA keys by default since 7.0, and 10.0 removed them. A host that was pinned with one goes
offline until it has another host key and `mach host ssh-trust` is run for it. No migration, route, tool or flag
changes.

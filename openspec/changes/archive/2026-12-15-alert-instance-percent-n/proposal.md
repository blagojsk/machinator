## Status

Drafted and built 2026-12-15 on `fix/alert-instance-name`. The repository work is done (tasks 1.1 to 1.3).

## Why

The owner standardised on `%N` ("Standardize on %N", 2026-12-15): the
alert unit is a template whose instance is `%N`, the failed unit's name without `.service`. With `%n` the instance
was `machinator-backup.service` and the alert unit's own `%i` read `machinator-backup.service failed`. The unit test
fails an `OnFailure=` that does not name the `%N` instance.

## What Changes

- Every `OnFailure=machinator-alert@%n.service` in `deploy/hub-backup/` and the two units
  `deploy/install.sh` writes becomes `OnFailure=machinator-alert@%N.service`.
- `test-units` requires that line and rejects any `OnFailure=` naming `%n`; `test-units-broken` proves the rejection.
- The `hub-backup` requirement on the units names `%N`.

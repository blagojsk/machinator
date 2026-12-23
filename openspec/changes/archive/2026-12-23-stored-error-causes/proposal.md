# Stored error causes

## Status

Built.

## Why

Text the hub stores or emits was built from an error's text: the deployment log, the backup log, events, a runbook
step's output and a channel test's result. A member could read the database's error, a dialled address or a request
URL there. A channel's URL is a secret, and a failed delivery put it in an event, the test result and the hub's log.

## What changes

- One helper in `internal/hub` says what text may be stored: a refusal's, a provider outage's or a named state's own,
  and otherwise fixed words. The hub logs the cause.
- A failed delivery's error holds no channel URL, token or answer of the receiver beyond its status. A mail server's
  refusal of the recipient is told with its code only.
- A preview that fails for a reason that is no refusal is tried again instead of being recorded as a skip, and it does
  not stop the pull request's other applications.
- A `MACHINATOR_SMTP_URL` that cannot be used is refused at startup without quoting it, and so is one with a path other
  than `/`.

## Impact

A member reads fixed words where they read a cause before. The hub's log still has the cause, except what would
hold a channel's secret: a failure whose text could quote it is logged without that text.

## Status

Approved 2026-12-11 (owner: "Proposed order (Recommended)", issue #178); batch 3, `batch/people`; nothing is
built yet. It has no migration. It is built after `project-access` has merged into the batch branch, because
that change owns the doors that create an invitation and the page its link opens (`design.md`).

The owner approved the plan's five product decisions on 2026-12-14 ("Yes, approve all five"). Two of
them are `project-access`'s and decide what this change sends and when:

1. No token and no tool creates an invitation; only the members page and `machinator user invite` do, so
   those two doors are the only ones that send.
2. An admin cannot invite an owner; an invitation lasts seven days; there is one live link per address per
   organization, so an email's link stops working when the address is invited again.

## Why

**What.** Invitation emails, sent through the SMTP sender the hub already runs for notification channels of
kind email, so creating an invitation delivers its one-time link instead of leaving `mach user add` as the only
way a person gets an account.

**Why it waits.** The machinery it reuses already exists — see the `organizations` and `configuration` specs:
`internal/hub/store`'s `CreateInvitation` already mints a hashed, one-time invitation row, and
`internal/hub/alert`'s SMTP sender already turns `MACHINATOR_SMTP_URL` into delivered mail for notification
channels of kind email. What is left is delivery of the invitation itself: rendering the invitation email,
sending it when an invitation is created, and deciding what happens when no SMTP server is configured.

## What Changes

- Sends the invitation's one-time link by email when an invitation is created, reusing the SMTP sender already
  configured by `MACHINATOR_SMTP_URL` for notification channels of kind email; the hub never stores the sent
  link.
- Creating an invitation with no `MACHINATOR_SMTP_URL` configured still succeeds and still returns the one-time
  link, exactly as today, so a hub with no mail server does not lose the ability to invite. The same holds when
  the delivery fails, and when `MACHINATOR_HUB_PUBLIC_URL` is unset, since the link is built from it.
- Adds no route, tool, table or migration. `machinator user invite`, which `project-access` adds, gains the
  `--smtp-url` and `--public-url` flags the hub already has.
- Updates the `--smtp-url` flag's help text and the `MACHINATOR_SMTP_URL` row in the `configuration` spec to say
  the variable now also carries invitation email, and that its absence now has a second consequence: an
  invitation is created but not sent.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `organizations`: the invitation requirement changes from "nothing sends an invitation" to a delivered email,
  reusing the SMTP sender already configured for notification channels, with its own scenario for no SMTP server
  configured.
- `configuration`: the `MACHINATOR_SMTP_URL` row's semantics gain invitation email, and its absence gains a
  second consequence.

## Prerequisites

The page that accepts an invitation is not built here, and neither is anything that creates one: today
`Store.CreateInvitation` has no caller outside its tests. Both belong to the change `project-access`, which adds
`Service.CreateInvitation`, the members page's invitation form, `machinator user invite` and the page at
`/invite/{token}`. This change is therefore built behind `project-access` in the same batch: the mailer and the
message need nothing from it, and the one call that sends is added once it has merged.

## Impact

Builds on `organizations` (the invitation row and its `Store` methods) and `configuration`
(`MACHINATOR_SMTP_URL`, already read by `internal/hub/alert` for email notification channels).

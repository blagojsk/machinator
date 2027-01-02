## Why

A hub that runs on while its secrets key is retired could still seal a second factor for a user who was created after
the retirement had locked the users. The secret was then sealed under a key that is gone, and the next start without a
key refused until the command ran again (#37, F114).

## What Changes

In wrapped mode, beginning or confirming a second factor also locks the active data key's row, which the retirement
deletes: one of the two waits for the other, whoever the user is. A retirement that finds something sealed meanwhile
says what, and to stop the hub.

## Impact

`internal/hub/store`, the spec `security`. No migration and no setting.

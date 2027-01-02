## Why

A hub that runs on while its secrets key is retired could still seal a second factor for a user who was created after
the retirement had locked the users. The secret was then sealed under a key that is gone, and the next start without a
key refused until the command ran again (#37, F114).

## What Changes

The retirement locks the data keys before it counts anything, and in wrapped mode beginning or confirming a second
factor locks the active one in place of the user: one of the two waits for the other, whoever the user is. A
retirement that still changes another number of values than it counted, or finds one left, says to stop the hub.

## Impact

`internal/hub/store`, the spec `security`. No migration and no setting.

## REMOVED Requirements

### Requirement: Six lifecycle verbs are six command kinds and nothing more

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A unit verb runs one systemctl argv and answers with its combined output

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A container verb is one Docker socket call, and an already-settled container is success

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Stopping a unit does not disable it, and disabling one does not stop it

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Every lifecycle verb needs the act scope and leaves an action event naming the actor

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The agent refuses to stop or disable the unit it runs in, and to stop its own container

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The six routes and the six tools mirror the restart pair exactly

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A lifecycle verb changes state, and ingest is what says so

**Reason**: machinator only monitors; starting and stopping units and containers is refused since 1.0.0, and the
code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

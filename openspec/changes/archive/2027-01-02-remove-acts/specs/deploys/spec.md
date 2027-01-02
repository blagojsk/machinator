## REMOVED Requirements

### Requirement: A deploy queues one row per host and does not wait for it to run

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The deployment row is the queue and is claimed exactly once

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The deploy command carries a `deploy` key with the application's full deploy spec

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The agent executes a deploy through a fixed sequence in `internal/deploy`

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Deploy arguments are refused before anything runs, never sanitised

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: An application's url may not carry a credential

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The compose project name carries the application id

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The build log records the combined output of every deploy step

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The build log also arrives live while the deployment runs

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Rolling back is a digest override brought up with every file the application has

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Five deploy kinds exist, three of which build an image first

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The source object grows keys rather than changing shape

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The deploy webhook authenticates by HMAC signature, not a bearer token

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Three credentials can trigger a deploy, each checked at its own door

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The hook secret is sealed, not hashed

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A host needs `git` and `docker compose` to deploy, and `pack` to build a buildpack application

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: One host's deployments run in the order they were queued

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A rollback uses the application's current source with the recorded commit and image set laid over it

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A deploy fails when its host cannot be reached, within a fixed timeout

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A deploy's outcome is an event, not an alert

**Reason**: machinator only monitors; deploys and rollbacks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

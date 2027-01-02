## REMOVED Requirements

### Requirement: A task is a stored command, and the command it runs names only the task's id

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A task is not the arbitrary-command endpoint the closed vocabulary refuses

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A task's argv is an array, bounded and refused rather than split

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A schedule is `every <n>m`, `every <n>h` or `daily at HH:MM` in UTC, due one interval later

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A due task is claimed by a compare-and-swap on `last_run_at`, never started twice

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A task runs on exactly one host, the first the application names that is reporting

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Every task run is an event bounded at 2000 characters, not an alert

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A task runs inside the application's container via `docker compose exec`

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A task run is bounded by a fixed timeout on both the hub and the agent

**Reason**: machinator only monitors; scheduled tasks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

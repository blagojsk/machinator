## REMOVED Requirements

### Requirement: A managed database is one container brought up through the deploy path; nothing waits on the result

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The databases, storage_targets, backup_schedules and backups tables

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Four engines are the whole vocabulary

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The generated compose file's naming and layout are contracts

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A database name matches [a-z][a-z0-9_]{0,30}

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A database's connection URL is shown once, and otherwise only on an explicit, scoped reveal

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: An application receives its databases' connection URLs automatically as secret environment variables

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: backup_database and restore_database carry the storage target's secret key in clear

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The agent's backup executor dumps, restores and health-checks each engine with its own argv

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A dump is streamed, hashed and uploaded under a fixed key shape

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The object store client signs its own requests with a Signature Version 4 of machinator's own

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A minute ticker queues due schedules and prunes backups past their keep count

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A restore is verified in a scratch container before it touches the real database

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The verify container is a deliberate, name-shaped exception to the container state diff

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Backup outcomes and action events are reported separately, neither in the alerting vocabulary

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Removing a database removes only the hub's record; the container, volume and objects stay

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The API exposes databases, backups and storage targets, answering before the work is done

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The MCP tool catalogue exposes databases and backups without ever returning a connection URL

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The CLI manages databases and storage targets against a running hub, not the database directly

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Destroying a database is an act of its own that removes its container, volume and record

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: remove_database takes one managed database's container, volume and directory off its host

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A managed stack removed on purpose leaves no alert open

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: MongoDB, KeyDB, Dragonfly and ClickHouse are deliberately not here

**Reason**: machinator only monitors; managed databases and their backups are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

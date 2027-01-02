## REMOVED Requirements

### Requirement: Runtime settings live on the application and are shaped per compose service

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Each settings field renders to a fixed compose key and is refused unless it validates

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A health check is an argv and never a shell string

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: `extra` is rendered last and may not name a key the schema already models

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A named volume is declared at the top level, and an empty service is skipped

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Every value is validated twice, and a value that cannot be rendered is rejected, never sanitised

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The settings column has exactly one writer

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Reading runtime settings means reading the application

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The deploy payload's `settings` key is additive, so older agents keep working

**Reason**: machinator only monitors; the settings a deploy renders are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

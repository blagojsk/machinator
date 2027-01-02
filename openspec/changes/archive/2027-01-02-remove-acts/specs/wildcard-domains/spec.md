## REMOVED Requirements

### Requirement: A wildcard domain is a property of one host, set by a plain write

**Reason**: machinator only monitors; instant addresses are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: An instant address gets an ordinary certificate; there is no wildcard certificate

**Reason**: machinator only monitors; instant addresses are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: An application gets its instant address the moment a deploy to a wildcard host succeeds

**Reason**: machinator only monitors; instant addresses are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A custom domain takes over as primary only when the application's domains were all instant

**Reason**: machinator only monitors; instant addresses are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Clearing or changing a host's wildcard domain removes the instant domains it had given out

**Reason**: machinator only monitors; instant addresses are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A host's wildcard domain is exposed through the CLI, the API, and the proxy tool

**Reason**: machinator only monitors; instant addresses are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Every domain listing marks whether a domain is instant

**Reason**: machinator only monitors; instant addresses are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

## REMOVED Requirements

### Requirement: A secret is a variable whose value is never shown again, not a different kind of row

**Reason**: a variable is read by deploys alone, and deploys are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: `scope` and `scope_id` are paired by a database check, and setting a name again is idempotent

**Reason**: a variable is read by deploys alone, and deploys are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A deployment is recorded by an id and a per-application sequence number

**Reason**: a variable is read by deploys alone, and deploys are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A variable's value is sealed with AES-256-GCM under a key derived per organization

**Reason**: a variable is read by deploys alone, and deploys are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A hub refuses to start when the database holds variables and no key is configured

**Reason**: it moves to the `security` spec unchanged in meaning.

**Migration**: none.

### Requirement: Resolving variables merges four scopes and is the one read that returns a secret in clear

**Reason**: a variable is read by deploys alone, and deploys are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Every other read redacts secrets; only the deploy and the hook secret reader see them

**Reason**: a variable is read by deploys alone, and deploys are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Bulk import accepts `.env`-style text with a defined quoting and comment rule

**Reason**: a variable is read by deploys alone, and deploys are gone.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Key rotation re-encrypts every ciphertext under the new key, one transaction per organization per table

**Reason**: it moves to the `security` spec unchanged in meaning.

**Migration**: none.

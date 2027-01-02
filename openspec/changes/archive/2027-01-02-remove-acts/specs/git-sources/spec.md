## REMOVED Requirements

### Requirement: A git source is one of two kinds, and an application names at most one

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Git sources are stored in one table shaped for either kind

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A git source's configuration is sealed, not hashed

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A git source's public key is deliberately kept in clear

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A deploy key is a hub-generated ed25519 keypair encoded in OpenSSH's own formats

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A GitHub App source stores an installation the operator already made

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A clone url may carry the installation token, and the agent keeps it out of every place it could land

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A push to GitHub authenticates by HMAC signature and dispatches to matching applications

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A push matching no application answers 202 with an empty list, not a refusal

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: `base_dir` and `watch_paths` decide which applications a push deploys

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A deploy can be pinned to a chosen commit, and a push webhook always is

**Reason**: machinator only monitors; git sources and push webhooks are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

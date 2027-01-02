## REMOVED Requirements

### Requirement: A preview is an application of its own, in the project's `preview` environment

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Preview settings turn previews on per application and bound them

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A preview is named from a pull request number or a checked label, never from a branch

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A pull request preview follows the pull request through one reconciliation

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The hub polls GitHub for pull requests, so previews need no inbound request

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A manual request creates a pull request preview or a branch preview

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The number of previews of one application is capped

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A preview that has not been deployed for `max_age_days` is removed

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Removing a preview brings its stack down on the host before its records go

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Removing a preview by hand needs the project, and the hierarchy is not deleted from under one

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A preview receives the variables of its own environment and application only

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Previews are read and acted on through the API, MCP, the CLI and the dashboard

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A poll error shows no cause

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A failure that is no refusal is not recorded as a skip

**Reason**: machinator only monitors; previews are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

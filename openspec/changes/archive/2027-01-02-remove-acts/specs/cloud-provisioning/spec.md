## REMOVED Requirements

### Requirement: Provisioning creates the machinator host before the provider is asked

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A ticker polls in-flight servers and reacts to provider-reported state

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Deleting a server removes the machinator host and marks the row deleted

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: An interrupted deletion is retried by the same ticker

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A provider is reached only from `internal/hub/cloud`

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The provider catalogue is Hetzner Cloud and DigitalOcean

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A credential is encrypted at rest and never returned by a read

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A deleted server's row is retained as history

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Neither cloud provider adapter has been verified against a real account

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Configuration for the public URL, the installer URL and a private repository token

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A provisioned server names a project and an environment

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A placement is written and read through project reach

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A server can be rebooted at its provider

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The cloud page places a server, shows its placement and reboots it

**Reason**: machinator only monitors; cloud servers are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

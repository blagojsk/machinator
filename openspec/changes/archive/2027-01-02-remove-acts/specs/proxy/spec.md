## REMOVED Requirements

### Requirement: The hub sends a host its whole route set as one command, never a delta

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The domains table and the host columns that support it

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A redirect is a domain, not a field on one

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The agent renders the Caddyfile and manages the proxy container

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Caddy owns the certificates

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A domain that cannot get a certificate is served over plain HTTP

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A host needs the docker CLI to serve a proxy

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A configure_proxy result carries the Caddyfile's hash and its whole log

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Proxy configuration is an action, scoped, and reconfigures affected hosts on every relevant change

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Nothing waits on an agent inside a proxy configuration request

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: One host's proxy configurations are applied one at a time, in order

**Reason**: machinator only monitors; the proxy on hosts is refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

## REMOVED Requirements

### Requirement: Building an image is a step of `deploy_application`, not a command kind of its own

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Build arguments are refused before the clone, never sanitised

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Each build kind runs a fixed command

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Build defaults, the commit-tagged image, and where the generated Dockerfile is written

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Build-time variables travel as the build's own arguments

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Registry credentials are sealed and never read back

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A registry credential is used on the host exactly like a variable, via `docker login`

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A build host builds and pushes; the hub then queues a plain `image` deploy per running host

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A build host without a registry is refused

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A build host may not also run the application

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: The build and the deploy that follows are separate deployment rows, each with its own number

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: A build's success or failure is still `deploy_succeeded` or `deploy_failed`

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: An interrupted build-then-deploy leaves the pushed image unrecovered, by design

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

### Requirement: Rolling back a built application rebuilds or reuses the registry image depending on where it was built

**Reason**: machinator only monitors; deploys are refused since 1.0.0 and their code goes.

**Migration**: none in machinator. The stored rows stay until a later release drops their tables.

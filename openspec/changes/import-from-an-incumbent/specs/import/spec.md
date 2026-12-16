## Purpose

Import reads an existing platform's instance and recreates its hosts, applications, databases and domains in
machinator.

## ADDED Requirements

### Requirement: Read an incumbent platform's instance

The system SHALL read an existing platform's instance — its database and the labels on its containers — to
learn what it manages.

#### Scenario: Import reads the incumbent's database and container labels

- **WHEN** an operator points import at an existing platform's instance
- **THEN** the system reads that instance's database and the labels on its containers

### Requirement: Recreate hosts, applications, databases and domains

The system SHALL recreate the incumbent instance's hosts, applications, databases and domains in machinator.

#### Scenario: Import recreates the incumbent's resources

- **WHEN** import finishes reading an incumbent instance
- **THEN** machinator has a host, an application, a database and a domain for each one the incumbent instance
  had

### Requirement: Agent installed on each imported host

The system SHALL install the agent on each host it imports.

#### Scenario: Agent installed on an imported host

- **WHEN** import recreates a host from the incumbent instance
- **THEN** the system installs the agent on that host

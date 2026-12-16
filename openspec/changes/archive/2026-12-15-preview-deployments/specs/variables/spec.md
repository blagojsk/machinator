## MODIFIED Requirements

### Requirement: Resolving variables merges four scopes and is the one read that returns a secret in clear

`Service.ResolvedVariables(app)` SHALL merge the four scopes in one query, widest first: organization, project,
environment, application, each overriding the last, returned sorted by name with the scope that won. It SHALL be
the only read in the hub that returns a secret in clear, and it SHALL be what a deploy injects — see the deploys
spec.

For a preview (the `preview-deployments` capability) the merge SHALL leave out the organization and the project
scope: a preview runs the code of whoever pushed its branch, and a value it is handed is a value that person
can read. The deploy and the resolved read SHALL share that rule, so what is shown is what a host is sent.

#### Scenario: An application-scoped variable overrides the same name set at a wider scope
- **WHEN** a name is set at both the organization scope and the application scope for one application
- **THEN** `Service.ResolvedVariables` returns the application-scoped value
- **AND** the result names the application as the scope that won

#### Scenario: A preview is resolved in a project with a project-scope secret
- **WHEN** a name is set at the project scope and another at the scope of the `preview` environment, and a
  preview's variables are resolved
- **THEN** the result holds the environment's variable and not the project's

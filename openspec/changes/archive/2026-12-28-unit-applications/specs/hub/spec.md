## MODIFIED Requirements

### Requirement: The hub groups a host's containers into discovered applications

`DiscoveredApplications` SHALL group a host's containers into the applications an existing deployment tool
already manages, from the labels it left on them, and SHALL add the systemd services `AppUnits` names — see the
`discovered-applications` spec.

#### Scenario: A host's containers carry another deployment tool's labels
- **WHEN** `DiscoveredApplications` is called for a host whose containers carry another deployment tool's own
  labels
- **THEN** it groups those containers into that tool's applications

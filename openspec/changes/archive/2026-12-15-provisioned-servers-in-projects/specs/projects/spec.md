## MODIFIED Requirements

### Requirement: A tag names a target in one of four tables, and deleting the target deletes its tags

`tags.target_id` SHALL carry no foreign key, because it names a row in one of four tables and `kind` says
which. Two things SHALL stand in for one: `Service.SetTag` SHALL refuse a target the organization does not
hold, and deleting a project, an environment, an application or a host SHALL delete its tags in the same
transaction.

A host SHALL be the fourth, not an exception to the other three. The rule SHALL live in
`OrgStore.RemoveHost`, the one statement every removal of a host goes through — `machinator host remove`,
`Service.DeleteServer`, `machinator cloud server remove` and the cleanup after a failed provisioning — so no
caller has to remember it. A tag on a host has been writable through `set_tag`,
`PUT /api/tags/{kind}/{id}/{tag}` and `machinator tag add` since tags existed, and a removed host left it
behind, naming nothing.

#### Scenario: Deleting a project deletes its own tags in the same transaction
- **WHEN** a project is deleted
- **THEN** every tag naming that project is deleted in the same transaction

#### Scenario: `Service.SetTag` refuses a target outside the caller's organization
- **WHEN** `Service.SetTag` is called with a target id the calling organization does not hold
- **THEN** the call is refused

#### Scenario: Removing a host deletes its own tags in the same transaction
- **WHEN** a host that carries a tag is removed, whether by `machinator host remove` or by deleting the
  provisioned server it was
- **THEN** every tag of kind `host` naming that host is deleted in the same transaction
- **AND** a tag of kind `host` naming another host, and a tag of another kind whose target has the same id,
  are unchanged

## MODIFIED Requirements

### Requirement: A runbook is a plan with a closed step vocabulary

A runbook SHALL be a plan written down once and carried out step by step: an ordered list of the act operations the
hub already offers, each naming what it acts on. The `runbooks` table SHALL hold the plan — a name, a description
and `steps` as JSONB — and `runbook_runs` SHALL hold one execution of it: who asked, who allowed it, how far it
got, and what each executed step printed.

The step vocabulary SHALL be closed, exactly as `model.CommandKind` is: `restart_unit`, `start_unit`, `stop_unit`,
`enable_unit`, `disable_unit`, `restart_container`, `start_container`, `stop_container`, `run_cleanup`,
`deploy_application`, `rollback_application`, `run_application_task` and `update_agent`, each
carrying the targets that operation needs — a host and a unit, a host and a container, the cleanup kinds, an
application by id, one of its tasks by id or name, a version. A host SHALL be named as every other path names one,
by id or by the name it was added with; an application SHALL be named by id alone, since an application's name is
unique only inside its own environment and a plan that named one would mean two things. `model.RunbookStep.Validate`
SHALL refuse any other kind and any missing target, in the store before a plan is written and again in
`StartRunbook` before a step reaches a host, so a row edited by hand is refused rather than sanitised. A runbook
SHALL hold at most 32 steps.

The six lifecycle steps take the same targets their restart neighbours do — a host and a unit, a host and a
container — and mean exactly what the `unit-and-container-lifecycle` spec says they mean, `stop_unit` leaving an
enabled unit to come back at the next boot and `disable_unit` leaving a running one running. A plan that wants a
unit down and kept down therefore SHALL carry both steps, in that order.

A runbook is not a new capability: every step SHALL be carried out through exactly the `Service` method the API and
the tool for that operation call, so a run does what its caller could have done one call at a time — in order, and
with a record of each step.

#### Scenario: A step names a kind outside the vocabulary
- **WHEN** a runbook step names a kind that is not one of `restart_unit`, `start_unit`, `stop_unit`,
  `enable_unit`, `disable_unit`, `restart_container`, `start_container`, `stop_container`, `run_cleanup`,
  `deploy_application`, `rollback_application`, `run_application_task` or `update_agent`
- **THEN** it is refused when the plan is written and again when the run is started

#### Scenario: A row edited by hand carries a missing target
- **WHEN** a runbook row edited directly in the store is missing a target its step kind requires
- **THEN** `StartRunbook` refuses it before the step reaches a host

#### Scenario: A plan exceeds the step limit
- **WHEN** a runbook plan is written with more than 32 steps
- **THEN** it is refused

#### Scenario: A plan takes a unit down and keeps it down
- **WHEN** a runbook plan means a unit to stay down across a reboot
- **THEN** it carries a `stop_unit` step and a `disable_unit` step, since neither does the other's work

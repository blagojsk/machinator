## MODIFIED Requirements

### Requirement: Deployment to a host builds nothing new

Deployment to a host SHALL be `deploy/install.sh agent` or `deploy/install.sh hub`, each idempotent, or by hand
from the same `deploy/` files the script embeds. `install.sh hub` SHALL ask the hub's `/version` for up to 60 seconds
after starting it, and SHALL take a refused or dropped connection as a hub that is still starting. Any HTTP answer SHALL
end the wait, a status other than 200 with a note, since a hub older than `/version` answers that way.

#### Scenario: An operator re-runs the install script

- **WHEN** `deploy/install.sh agent` or `deploy/install.sh hub` is run again on a host it has already installed
- **THEN** the script completes idempotently

#### Scenario: The hub is still starting when the installer first asks

- **WHEN** the first requests of `deploy/install.sh hub` are refused or dropped and a later one is answered
- **THEN** the script goes on to its closing instructions and exits 0

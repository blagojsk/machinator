## REMOVED Requirements

### Requirement: The hosted service's production database is backed up nightly by the host
**Reason**: Hosting a deployment of machinator is operated outside this repository.
**Migration**: A hub installed with `deploy/install.sh hub --with-backup` backs itself up as the `hub-backup` spec says.

### Requirement: The hosted hub's secrets key is a systemd credential the owner places
**Reason**: Hosting a deployment of machinator is operated outside this repository.
**Migration**: Place the key in `/etc/machinator/hub.env` as `MACHINATOR_SECRETS_KEY`, or in a file named by
`MACHINATOR_SECRETS_KEY_FILE`.

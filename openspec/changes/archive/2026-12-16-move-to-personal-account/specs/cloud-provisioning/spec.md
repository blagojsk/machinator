## MODIFIED Requirements

### Requirement: Configuration for the public URL, the installer URL and a private repository token

`MACHINATOR_HUB_PUBLIC_URL`/`--public-url` SHALL be the URL a provisioned server's agent reaches this hub at;
empty SHALL refuse `ProvisionServer` with a clear message, since there is no point creating a server whose agent
has nowhere to report to. `MACHINATOR_HUB_INSTALLER_URL`/`--installer-url` SHALL be where cloud-init fetches
`deploy/install.sh` from, default
`https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh`.
`MACHINATOR_GITHUB_TOKEN`/`--github-token` SHALL be sent to the installer for a private deployment of
machinator's own repository — see the `configuration` spec.

#### Scenario: Provisioning is refused with no public URL configured
- **WHEN** `Service.ProvisionServer` is called with `MACHINATOR_HUB_PUBLIC_URL` empty and no `--public-url` given
- **THEN** provisioning is refused with a message naming the missing public URL

#### Scenario: The installer URL defaults to the published install script
- **WHEN** `MACHINATOR_HUB_INSTALLER_URL`/`--installer-url` is not given
- **THEN** cloud-init fetches the installer from
  `https://raw.githubusercontent.com/blagojsk/machinator/master/deploy/install.sh`

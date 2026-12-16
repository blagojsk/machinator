# Variables and secrets

## Purpose

A variable and a secret are one kind of row: a secret is a variable whose value is never shown again. This
capability defines the variable table and its scoping, encryption at rest, resolution and redaction for readers,
bulk `.env`-style import, and key rotation.

## Requirements

### Requirement: A secret is a variable whose value is never shown again, not a different kind of row

The system SHALL record every variable and secret in one table:

| Table | Holds |
|---|---|
| `variables` | id, org_id, scope, scope_id, name, value_ciphertext, secret, build_time, created_at, updated_at; unique on (org_id, scope, scope_id, name) |

Every value SHALL be encrypted at rest whether or not `secret` is set, so there is one write path and one read
path and no row whose protection depends on a boolean having been right. `secret` SHALL decide display alone.

A variable SHALL NOT be marked `build_time` when its name is one `docker` reads for itself — `DOCKER_HOST`,
`DOCKER_CONFIG`, `PATH` and the others the `secrets-off-argv` spec lists: setting one and importing many SHALL
refuse it, by name and not by value, through the API, the MCP tools and the CLI alike, since a build hands its
build-time variables to `docker` as its environment.

#### Scenario: A non-secret variable is encrypted at rest the same as a secret
- **WHEN** a variable is written with `secret` unset
- **THEN** its value is encrypted at rest exactly as a variable with `secret` set would be

### Requirement: `scope` and `scope_id` are paired by a database check, and setting a name again is idempotent

`scope` SHALL be `organization`, `project`, `environment` or `application`; `scope_id` SHALL be the project,
environment or application it is set on and `''` for the organization, which the database pairs with a check —
`(scope = 'organization') = (scope_id = '')` — so a row nothing could resolve cannot be written by any path.
Setting the same name at the same scope again SHALL be an `ON CONFLICT` update that keeps the id, which is what
makes `var set` idempotent and an import re-runnable. Setting or importing a variable at the organization scope,
and deleting one, SHALL need a principal that reaches every project — an `owner` or an `admin`, or a token that
is not restricted — since that scope is resolved into every project's deploys; see the `project-access` spec.

#### Scenario: The database rejects a scope and scope_id that cannot be resolved
- **WHEN** a variable row is written with `scope = 'organization'` and a non-empty `scope_id`, or with a
  non-organization `scope` and an empty `scope_id`
- **THEN** the database's check constraint rejects the write

#### Scenario: Setting the same name at the same scope again keeps the row's id
- **WHEN** `var set` is called twice for the same name at the same scope
- **THEN** the second call updates the existing row rather than creating a second one
- **AND** the row's id is unchanged

### Requirement: A deployment is recorded by an id and a per-application sequence number

The system SHALL record every deployment as a row:

| Table | Holds |
|---|---|
| `deployments` | id (8 hex), org_id, application_id, host_id, number, kind (`deploy`\|`rollback`), rollback_of, commit_sha, image_set (jsonb), log, status (`queued`\|`running`\|`succeeded`\|`failed`), actor, created_at, started_at, finished_at; unique on (org_id, application_id, number, host_id) |

See the deploys spec for how a deployment is queued and run, and the store spec for this table's full column
set as it stands after later migrations.

#### Scenario: A deployment's number is unique per application and host
- **WHEN** two deployment rows are written for the same organization, application and host
- **THEN** they carry different `number` values

### Requirement: A variable's value is sealed with AES-256-GCM under a key derived per organization

`MACHINATOR_SECRETS_KEY` SHALL be base64 of 32 bytes. From it, HKDF-SHA256 SHALL derive a key per organization —
salt `machinator/variables/v1`, info `organization <id>` — and the value SHALL be sealed with AES-256-GCM under
that key, with a fresh random 12-byte nonce per write stored in front of the ciphertext and the organization id
as the additional data. A ciphertext moved into another organization's row SHALL therefore fail to open twice
over: under the wrong key, and against the wrong additional data. A wrong key, a wrong organization and a
tampered ciphertext SHALL be one error — `store.ErrDecrypt` — because GCM cannot tell them apart and nothing
above it should; the API SHALL answer it and a missing key alike with 500, since a hub that cannot open its own
rows is misconfigured rather than badly asked.

#### Scenario: A ciphertext moved to another organization's row fails to decrypt
- **WHEN** a variable's ciphertext is read under an organization id other than the one it was sealed with
- **THEN** decryption fails with `store.ErrDecrypt`

#### Scenario: A missing key and a decrypt failure both answer 500
- **WHEN** the API needs to decrypt a variable and either the key is missing or decryption fails
- **THEN** the API answers 500

### Requirement: A hub refuses to start when the database holds variables and no key is configured

The system SHALL refuse to start when the database holds a value in any sealed column of the rotation inventory
(the key rotation requirement below), not variables alone, and no key is configured: neither
`MACHINATOR_SECRETS_KEY` nor `MACHINATOR_SECRETS_KEY_FILE`. The refusal SHALL name both settings and the count
of each kind it found. A hub with no sealed value and no key SHALL start normally — nothing has needed one yet.
A hub whose `secrets_keys` holds a row needs the key file whatever else it holds; see the `security` spec.

#### Scenario: A hub with stored variables and no configured key refuses to start
- **WHEN** the database holds one or more variable rows and neither `MACHINATOR_SECRETS_KEY` nor
  `MACHINATOR_SECRETS_KEY_FILE` is set
- **THEN** the hub refuses to start

#### Scenario: A hub with only a deploy hook secret and no key refuses to start
- **WHEN** the database holds no variable and one application with a `hook_secret`, and no key is configured
- **THEN** the hub refuses to start, and the message counts the hook secret

#### Scenario: A hub with no stored variables and no key starts normally
- **WHEN** the database holds no sealed value and no key is configured
- **THEN** the hub starts normally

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

### Requirement: Every other read redacts secrets; only the deploy and the hook secret reader see them

`OrgStore.ListVariables` — which the API, MCP, the dashboard and `mach var list` all use — SHALL replace every
secret's value with `<secret>` in the store itself, so no caller can forget to; the resolved endpoint SHALL
redact on top of that, and the only two things that ever see a value SHALL be the deploy and, for the webhook's
own secret, `OrgStore.HookSecret`.

#### Scenario: Listing variables never returns a secret's value
- **WHEN** the API, MCP, the dashboard or `mach var list` lists an organization's variables
- **THEN** every row with `secret` set carries `<secret>` in place of its value

### Requirement: Bulk import accepts `.env`-style text with a defined quoting and comment rule

Bulk import SHALL take a `.env`-style body: `NAME=value` lines, blank lines and `#` comments ignored, an
optional `export ` prefix dropped. Single quotes SHALL be literal; double quotes SHALL take `\n`, `\r`, `\t`,
`\\` and `\"` and leave every other backslash alone, because a password with one in it is more common than an
escape nobody meant. An unquoted value SHALL lose a trailing ` #comment`; inside quotes a `#` SHALL be part of
the value.

#### Scenario: A single-quoted value is taken literally
- **WHEN** a bulk import line reads `NAME='va\nlue'`
- **THEN** the imported value is the literal text `va\nlue`, with no escape applied

#### Scenario: A double-quoted value applies the defined escapes
- **WHEN** a bulk import line reads `NAME="va\nlue"`
- **THEN** the imported value contains a newline in place of `\n`

#### Scenario: An unquoted value drops a trailing comment
- **WHEN** a bulk import line reads `NAME=value #comment`
- **THEN** the imported value is `value`, with the trailing ` #comment` dropped

#### Scenario: A `#` inside quotes is part of the value
- **WHEN** a bulk import line reads `NAME="va#lue"`
- **THEN** the imported value is `va#lue`, with the `#` kept

### Requirement: Key rotation re-encrypts every ciphertext under the new key, one transaction per organization per table

A key rotation SHALL re-encrypt every value in every sealed column. The rotation inventory is these ten and
nothing else, and a `BYTEA` column that is neither in it nor `secrets_keys.wrapped` SHALL fail the schema test,
so a table added later cannot be left out:

| Table | Column | Key derived per | May be NULL |
|---|---|---|---|
| `variables` | `value_ciphertext` | organization | no |
| `cloud_credentials` | `token_ciphertext` | organization | no |
| `git_sources` | `config_ciphertext` | organization | no |
| `registries` | `secret_ciphertext` | organization | no |
| `tunnel_credentials` | `config_ciphertext` | organization | no |
| `databases` | `credentials_ciphertext` | organization | no |
| `storage_targets` | `secret_ciphertext` | organization | no |
| `engine_targets` | `url_ciphertext` | organization | yes |
| `applications` | `hook_secret` | organization | yes |
| `users` | `totp_secret_ciphertext` | user | yes |

All ten SHALL be ciphertext under keys derived from the same master, so a rotation that left one out would
leave its values permanently undecryptable once the old key is gone. The nine organization columns SHALL be
re-encrypted one transaction per organization per table, and not one for the hub, because a rotation is a long
write over rows a running hub is also reading, and this keeps each organization's rows consistent without
holding a lock over everyone else's for the length of the run. A NULL value SHALL be passed over. Each update
SHALL match the row only while it still holds the ciphertext the run read (`AND <column> = <what was read>`);
a row that no longer does was written meanwhile, SHALL be left as written and counted as skipped, and is found
by the next pass if it is still under the old key. A rotation SHALL therefore never put an older value back. An
organization that fails SHALL stop the run with its own rows of that table untouched and the ones before it
already under the new key, which the counts say.

`users.totp_secret_ciphertext` SHALL be re-encrypted, each under its per-user key derived from the new key, in
one transaction of its own after the last organization. A second factor left under the old key would never
verify again, and with `MACHINATOR_HUB_REQUIRE_TWO_FACTOR` on nobody could sign in. The transaction SHALL lock
the rows it reads (`SELECT ... FOR NO KEY UPDATE`), so an enrolment a running hub starts or confirms meanwhile is
never overwritten with the re-sealed older secret.

The run SHALL be resumable. For every row of every kind it SHALL first try to open the ciphertext under the new
key; a row that opens SHALL be left as it is and counted as skipped; a row that does not SHALL be opened under
the old key and re-sealed under the new; a row that opens under neither SHALL stop the run with
`store.ErrDecrypt`, naming the table and the organization or user id and never the value. A run repeated after
a failure SHALL therefore finish what the first left, and a run on a hub already rotated SHALL change nothing.
The counts SHALL give re-encrypted and skipped for each of the ten columns.

How a rotation is asked for depends on the hub's mode (`security` spec):

| Mode | `mach secrets rotate --new-key <base64>` | `mach secrets rotate` |
|---|---|---|
| direct | re-encrypts under the key given, with counts printed. The hub is stopped first: a hub left running holds only the old key and cannot open a row once it has moved. The operator then puts the new key where the hub reads its key before the hub starts again, or it will not open a single row | refused: `--new-key is required` |
| wrapped | refused: `this hub keeps its data keys in the database; run secrets rotate without --new-key, or replace the key file` | starts or advances the hub-run rotation of the `security` spec, with counts printed, and ends with `the previous key is retired 24 hours after the last row moved` |

In direct mode the users' transaction SHALL, when it re-sealed at least one secret, delete every row of
`recovery_codes` and print how many: a recovery code is a keyed hash, the hub does not hold the code, and so it
cannot be moved to the new key. A person then makes new codes at `/settings/security`; their authenticator still
works. A run that re-sealed no secret, the same key as the one in use or a repeat of a finished run, SHALL
delete no recovery code, so the codes people made under the new key survive it. In wrapped mode no recovery code
is deleted (`security` spec, "Recovery codes survive a data key rotation").

#### Scenario: Rotation re-encrypts all four secret kinds together
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a direct hub holding a value in each of the nine
  organization columns
- **THEN** every one of them, the five kinds the rotation already covered and the four it left out, opens under
  the new key and not under the old one
- **AND** the counts re-encrypted for each column are printed

#### Scenario: A managed database's password survives a rotation
- **WHEN** a rotation runs on a hub holding a managed database, a storage target, an engine target with a URL and
  an application with a deploy hook
- **THEN** the database's password, the storage target's secret, the engine target's URL and the hook secret
  are all read back unchanged under the new key

#### Scenario: A value written while its table is being re-encrypted
- **WHEN** a variable is set after the run has read its row and before the run updates it
- **THEN** the run's update changes no row, the variable keeps the value that was set, and it is counted as
  skipped

#### Scenario: A column nobody classified
- **WHEN** a migration adds a `BYTEA` column that is not in the rotation inventory
- **THEN** the schema test fails, naming the table and the column

#### Scenario: Rotation re-encrypts the TOTP secrets
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a hub where two users have enrolled
- **THEN** both `totp_secret_ciphertext` values open under the new key and not under the old one
- **AND** the count printed for users is 2

#### Scenario: Rotation deletes the recovery codes
- **WHEN** `mach secrets rotate --new-key <base64>` runs on a direct hub holding twenty recovery codes
- **THEN** `recovery_codes` is empty and the count printed for it is 20

#### Scenario: A run after a failure finishes the rotation
- **WHEN** a rotation fails in the TOTP transaction, leaving every organization under the new key, and the same
  command is run again
- **THEN** every organization's rows are skipped, the TOTP secrets are re-encrypted and the run succeeds

#### Scenario: A second run changes nothing
- **WHEN** `mach secrets rotate` is run twice with the same `--new-key`
- **THEN** the second run re-encrypts 0 rows and counts every row as skipped

#### Scenario: A run with the key already in use keeps the recovery codes
- **WHEN** the hub's environment already carries the new key and `mach secrets rotate` runs with that same key
- **THEN** no recovery code is deleted

#### Scenario: A failing organization stops the run with earlier organizations already rotated
- **WHEN** key rotation fails partway through one organization's rows
- **THEN** that organization's rows are left untouched
- **AND** organizations already processed before the failure remain re-encrypted under the new key

#### Scenario: The hub cannot open any row until the environment carries the new key
- **WHEN** a direct-mode rotation has completed and the hub is restarted without the new key configured in its
  environment or its key file
- **THEN** the hub cannot decrypt any sealed row

#### Scenario: `--new-key` on a wrapped hub
- **WHEN** `mach secrets rotate --new-key <base64>` runs against a database whose `secrets_keys` holds a row
- **THEN** it exits non-zero with the refusal above and no row changes

# Build packs

## Purpose

Build packs are the three deploy kinds — `dockerfile`, `static` and `buildpack` — that build the image an
application runs before compose brings it up. They run as steps inside `deploy_application` rather than as a
command kind of their own, and this capability covers how a build runs, how build-time variables and private
registries reach it, and how a build host separates building an image from running it.

## Requirements

### Requirement: Building an image is a step of `deploy_application`, not a command kind of its own

`dockerfile`, `static` and `buildpack` SHALL all be steps of `deploy_application`, so the vocabulary in
`model.CommandKind` gains nothing new for a build on the target host. All three SHALL end at the generated
one-service compose file that kind `image` already brings up (see the deploys spec), so runtime settings, the
proxy's routes and rollback by digest keep working with nothing new under them.

#### Scenario: A `dockerfile` application deploys
- **WHEN** an application of kind `dockerfile` is deployed
- **THEN** the build runs as a step of `deploy_application`, and no new command kind is introduced for it

### Requirement: Build arguments are refused before the clone, never sanitised

After the clone, and before the compose file is written, `internal/deploy` SHALL run one build. Every argument
SHALL reach `exec.Command` as a value of its own, and a dockerfile, a context or a build directory that is not a
path inside the repository SHALL be refused **before the clone**, never sanitised.

#### Scenario: A dockerfile path escapes the repository
- **WHEN** an application's `dockerfile` path is not inside the repository
- **THEN** the deploy is refused before the clone runs

### Requirement: Each build kind runs a fixed command

Each build kind SHALL run exactly the command shown for it, with every argument reaching `exec.Command` as a
value of its own.

| Kind | What runs |
|---|---|
| `dockerfile` | `docker build -t machinator/<application id>:<commit> -f <dockerfile> [--build-arg NAME …] <context>`, each value in the environment `docker` is started with |
| `static` | the same, over a Dockerfile machinator generated: `FROM nginx:alpine` and `COPY <build_dir> /usr/share/nginx/html` |
| `buildpack` | `pack build machinator/<application id>:<commit> --builder <builder> --path <context> [--env-file <file>]`, the file of mode 0600 holding `NAME=value` lines and removed when `pack` returns |

#### Scenario: A `static` kind is built
- **WHEN** an application of kind `static` is built
- **THEN** `internal/deploy` generates a Dockerfile of `FROM nginx:alpine` and `COPY <build_dir>
  /usr/share/nginx/html`, and builds it with `docker build`

### Requirement: Build defaults, the commit-tagged image, and where the generated Dockerfile is written

`dockerfile` SHALL default to `Dockerfile`, `context` and `build_dir` SHALL default to the application's base
directory, and `builder` SHALL default to `paketobuildpacks/builder-jammy-base`. The image tag SHALL carry the
commit, so a second deploy of one commit is one image and a rollback still names something exact. The generated
Dockerfile for `static` SHALL be written beside the checkout rather than inside it —
`<application id>.static.Dockerfile`, like the deploy key's own file — so a repository cannot contain a path that
collides with it. A `build_dir` that is not under `context` SHALL be refused rather than made to work by widening
the context behind the caller's back. A built kind SHALL NOT pull: the image it names was made on that host a
moment ago and exists in no registry to be pulled from. The build's output SHALL be part of the build log, which
is the whole of why a failed build failed.

#### Scenario: The same commit is deployed twice
- **WHEN** one commit is deployed twice for a built kind
- **THEN** both deploys tag the image `machinator/<application id>:<commit>`, so the second deploy reuses the
  same image and a rollback still names something exact

#### Scenario: A `build_dir` outside the build context
- **WHEN** an application's `build_dir` is not under its `context`
- **THEN** the build is refused, rather than the context being widened to include it

### Requirement: Build-time variables travel as the build's own arguments

The resolved variables SHALL travel as they always did and become the `.env`; the ones marked `build_time` SHALL
travel again in the spec's own `build_args` and SHALL be the only ones a build is given — `--build-arg NAME` for
Docker, the value being in the environment `docker` is started with, and `--env-file` for `pack`; no value is an
argument of either, so none is in a process list. A run-time variable SHALL NOT be a build argument, because a build
argument is baked into an image layer and readable by anyone who can pull it, so a build-time variable's value is
in the image's history however `docker` was handed it. `docker` SHALL be started with a clean
environment, and a build-time variable named for something `docker` reads for itself SHALL be refused, by name
and before `docker` starts — `DOCKER_HOST`, `DOCKER_CONFIG` and `PATH` among them, with the rest as the
`secrets-off-argv` spec lists them.

#### Scenario: A run-time variable is not exposed to the build
- **WHEN** a variable is not marked `build_time`
- **THEN** it appears in the application's `.env` but is not passed as a `--build-arg` or in the `--env-file` to the
  build

### Requirement: Registry credentials are sealed and never read back

A `registries` row SHALL hold a server, a username and a password sealed under the organization's own derived
key — the fourth thing in machinator that is sealed rather than hashed, beside a variable's value, a hook secret
and a git source's configuration, and for the same reason: `docker login` takes the password itself.
`Service.CreateRegistry` SHALL need the `act` scope and SHALL leave an action event, and creating or deleting a
registry SHALL need a principal that reaches every project, since any project's application may name it. **No read
SHALL return a password** — not an endpoint, not a tool, not a CLI subcommand — and `mach registry show` SHALL
deliberately not exist; `model.Registry` SHALL have no field for a password, so nothing can leak one by forgetting
to redact.

#### Scenario: A registry is created
- **WHEN** `Service.CreateRegistry` is called
- **THEN** it requires the `act` scope, writes an action event naming the actor, and seals the password under the
  organization's own derived key

#### Scenario: No API, tool or CLI command can read a registry password back
- **WHEN** any endpoint, tool or CLI subcommand reads back a registry
- **THEN** the password is never included, because `model.Registry` has no field for it

### Requirement: A registry credential is used on the host exactly like a variable, via `docker login`

An application that names a registry SHALL carry the credential in its deploy payload, in clear, over the agent's
own authenticated long-poll — recorded here for the same reason the variables and a deploy key are: nothing on a
host can open a ciphertext the hub sealed. `internal/deploy` SHALL run
`docker login <server> --username <username> --password-stdin` **with the password on the child's standard
input**, never in an argument where every process on the host could read it out of `/proc`, before it pulls or
pushes, and SHALL log out afterwards on the failure path too. Kind `image` may therefore name a private image.

#### Scenario: A build or pull from a private registry fails
- **WHEN** a pull or push from a named registry fails after `docker login`
- **THEN** the agent still logs out of the registry on that failure path

### Requirement: A build host builds and pushes; the hub then queues a plain `image` deploy per running host

`applications.build_host_id` SHALL name a host that builds instead of the hosts that run the application. The hub
SHALL send it the new command kind `build_application`, carrying the same `deploy` spec plus the repository to
push to; that host SHALL clone, build, and `docker push`
`<server>/<username>/machinator-<application id>:<commit>`, bring nothing up, and answer with the commit and the
digest the registry gave. Only then SHALL the hub queue the deploy: one row per host the application runs on,
each carrying that digest and each a plain `image` deploy of it.

#### Scenario: A build host builds an application with two running hosts
- **WHEN** an application with a `build_host_id` and two running hosts is deployed
- **THEN** the build host builds and pushes the image, and only after it succeeds does the hub queue two `image`
  deploy rows, one per running host, each pinned to the pushed digest

### Requirement: A build host without a registry is refused

A build host without a registry SHALL be refused, both in `Service` and in `mach app add`, because an image built
on one machine and run on another has to travel, and a registry is the only way it can; letting it through would
be a build with nowhere to put what it made.

#### Scenario: `mach app add` names a build host with no registry
- **WHEN** `mach app add` is given a `build_host_id` but no registry
- **THEN** it is refused

### Requirement: A build host may not also run the application

Which row is the build and which is a deploy SHALL be decided by the host the row names, and one host in both
roles would be one row for two jobs, so a build host SHALL NOT also be one of the hosts the application runs on.

#### Scenario: An application names the same host to build and to run
- **WHEN** an application's `build_host_id` is also one of the hosts it runs on
- **THEN** it is refused

### Requirement: The build and the deploy that follows are separate deployment rows, each with its own number

The build SHALL be its own act on the builder, with its own log and its own outcome; the deploy that follows
SHALL be the next number, because giving them one number would make "deployment 7 on host x" mean two different
jobs. `POST …/deploy` SHALL answer 202 with the build's row, and the deploy's rows SHALL appear only once the
build has succeeded.

#### Scenario: A build host application is deployed
- **WHEN** `POST …/deploy` is called for an application with a build host
- **THEN** it answers 202 with the build's deployment row, and the deploy's own rows appear only after the build
  succeeds

### Requirement: A build's success or failure is still `deploy_succeeded` or `deploy_failed`

A build SHALL succeed and fail as `deploy_succeeded` and `deploy_failed`, because it is a step of a deploy and not
a third thing to alert on. Which step it was SHALL be identified by the host the event names.

#### Scenario: A build fails on the build host
- **WHEN** a build fails on the build host
- **THEN** a `deploy_failed` event is recorded naming the build host, and no new event kind is introduced for it

### Requirement: An interrupted build-then-deploy leaves the pushed image unrecovered, by design

A hub that stops between the build and the deploy SHALL leave the image pushed and nothing queued, and nothing
SHALL recover it automatically. This is deliberate: the tag carries the commit, so the next deploy of the same
commit finds the image already built and pays only the cheap half again.

#### Scenario: The hub stops after a build push but before queuing the deploy
- **WHEN** the hub stops after a build host has pushed its image but before the resulting deploy rows are queued
- **THEN** nothing automatically queues those rows, and the next deploy of the same commit reuses the already
  built and pushed image

### Requirement: Rolling back a built application rebuilds or reuses the registry image depending on where it was built

Rolling back a built application built on its own hosts SHALL re-run the build at the recorded commit, because
the image it made has no registry to come back from, and the digest pin laid over it is what makes it exact while
the image is still there. Rolling back one built on a build host SHALL NOT rebuild at all: the recorded digest is
in the registry, and the rollback SHALL be the plain `image` deploy of it that every other row of that
application already is.

#### Scenario: Rolling back an application built on its own hosts
- **WHEN** an application built on its own hosts (no `build_host_id`) is rolled back
- **THEN** the rollback re-runs the build at the recorded commit rather than pulling from a registry

#### Scenario: Rolling back an application built on a build host
- **WHEN** an application built on a build host is rolled back
- **THEN** the rollback does not rebuild, and instead deploys the recorded digest from the registry like any
  other `image` deploy

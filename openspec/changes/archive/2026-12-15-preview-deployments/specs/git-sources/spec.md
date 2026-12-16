## MODIFIED Requirements

### Requirement: A push to GitHub authenticates by HMAC signature and dispatches to matching applications

`POST /api/hooks/github/{source}` SHALL carry no bearer token: its credential SHALL be
`X-Hub-Signature-256: sha256=<hex HMAC-SHA256 of the raw body>` under the source's own webhook secret, compared in
constant time, and it SHALL be mounted outside `MACHINATOR_HUB_API_ALLOW` exactly as `/api/agent/*` and
`POST /api/hooks/{application_id}` are, because a git host pushes from wherever it runs. An unknown source, a
missing signature and a wrong one SHALL all answer **404**.

The endpoint SHALL read the `X-GitHub-Event` header after the signature has been verified. For `push`, and for
a request with no such header, it SHALL dispatch by `repository.full_name` and `ref` to every application on
that source that is not a preview, deploy each at the pushed commit with the actor `hook`, and answer **202**
with the queued rows. For `pull_request` it SHALL hand the pull request to the reconciliation of the
`preview-deployments` capability with the actor `hook` — the actions `opened`, `reopened` and `synchronize` as
an open pull request and `closed` as a closed one — and answer **202** with the deployments that queued, `[]`
when none did. Any other event, and any other `pull_request` action, SHALL answer **202** with `[]` and do
nothing. The same route serves both events: a GitHub App posts every event it is subscribed to at one address.

#### Scenario: A push arrives with a wrong signature
- **WHEN** a request to `POST /api/hooks/github/{source}` carries a wrong `X-Hub-Signature-256` value
- **THEN** it answers 404, the same answer as for a source that does not exist

#### Scenario: A push matches applications on the source
- **WHEN** a push's `repository.full_name` and `ref` match applications on that source
- **THEN** each matching application is deployed at the pushed commit with the actor `hook`, and the endpoint
  answers 202 with the queued rows

#### Scenario: A push to a branch a preview was created from
- **WHEN** a push names the head branch of a pull request that has a preview
- **THEN** the push deploys no preview, and the `pull_request` event or the poll deploys it once

#### Scenario: A pull request event arrives with a wrong signature
- **WHEN** a request with `X-GitHub-Event: pull_request` carries a wrong `X-Hub-Signature-256` value
- **THEN** it answers 404 and nothing is read from its body

#### Scenario: A pull request is opened
- **WHEN** a signed request with `X-GitHub-Event: pull_request` and the action `opened` arrives for a
  repository an application with previews enabled names
- **THEN** the pull request is reconciled and the endpoint answers 202 with the queued deployment

#### Scenario: An event the hub does nothing with
- **WHEN** a signed request arrives with `X-GitHub-Event: issues`, or with a `pull_request` action of `labeled`
- **THEN** the endpoint answers 202 with `[]` and nothing is written
